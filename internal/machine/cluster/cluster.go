package cluster

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/psviderski/uncloud/api/pb"
	"github.com/psviderski/uncloud/internal/corrosion"
	"github.com/psviderski/uncloud/internal/machine/network"
	"github.com/psviderski/uncloud/internal/machine/store"
	"github.com/psviderski/uncloud/internal/secret"
	"github.com/psviderski/uncloud/pkg/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// storeKeyNetwork6 is the cluster store key for the optional IPv6 network machine subnets are allocated from.
// IPv6 is not enabled for the cluster if the key is not set.
const storeKeyNetwork6 = "network6"

type Cluster struct {
	pb.UnimplementedClusterServer

	store      *store.Store
	corroAdmin *corrosion.AdminClient
	// machineID is the ID of the current machine that is running the cluster service.
	machineID string
	// initialised is closed when the machine is configured as a member of a cluster.
	initialised <-chan struct{}
	// ready is closed when the cluster controller has finished starting all components
	// and the machine is ready to serve cluster requests.
	ready <-chan struct{}
}

func NewCluster(store *store.Store, corroAdmin *corrosion.AdminClient, initialised, ready <-chan struct{}) *Cluster {
	return &Cluster{
		store:       store,
		corroAdmin:  corroAdmin,
		initialised: initialised,
		ready:       ready,
	}
}

// UpdateMachineID updates the current machine ID that is running the cluster service.
func (c *Cluster) UpdateMachineID(mid string) {
	c.machineID = mid
}

// Init initialises the cluster state with the IPv4 network machine subnets are allocated from. If network6 is valid,
// IPv6 is enabled for the cluster and every machine is additionally allocated an IPv6 subnet from network6.
func (c *Cluster) Init(ctx context.Context, network, network6 netip.Prefix) error {
	select {
	case <-c.initialised:
		return fmt.Errorf("cluster is already initialised on this machine")
	default:
	}

	if err := c.store.Put(ctx, "network", network.String()); err != nil {
		return fmt.Errorf("put network to store: %w", err)
	}
	if network6.IsValid() {
		if err := c.store.Put(ctx, storeKeyNetwork6, network6.Masked().String()); err != nil {
			return fmt.Errorf("put IPv6 network to store: %w", err)
		}
	}
	if err := c.store.Put(ctx, "created_at", time.Now().UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("put created_at to store: %w", err)
	}
	return nil
}

// checkReady checks if the machine is ready to serve cluster requests (store synced, cluster components started).
func (c *Cluster) checkReady() error {
	select {
	case <-c.ready:
		return nil
	default:
		return status.Error(codes.Unavailable, "machine is not ready to serve cluster requests")
	}
}

// AddMachine adds a machine to the cluster.
func (c *Cluster) AddMachine(ctx context.Context, req *pb.AddMachineRequest) (*pb.AddMachineResponse, error) {
	if err := c.checkReady(); err != nil {
		return nil, err
	}

	return c.AddMachineWithoutReadyCheck(ctx, req)
}

// AddMachineWithoutReadyCheck adds a machine to the cluster without checking if the cluster is ready.
// This is used internally during cluster initialisation to add the first machine.
func (c *Cluster) AddMachineWithoutReadyCheck(
	ctx context.Context, req *pb.AddMachineRequest,
) (*pb.AddMachineResponse, error) {
	if req.Name != "" {
		if err := api.ValidateMachineName(req.Name); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}
	if req.Network == nil {
		return nil, status.Error(codes.InvalidArgument, "network not set")
	}
	if err := req.Network.Validate(); err != nil {
		return nil, err
	}
	if len(req.Network.Endpoints) == 0 {
		return nil, status.Error(codes.InvalidArgument, "endpoints not set")
	}
	if req.PublicIp != nil {
		ip, err := req.PublicIp.ToAddr()
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid public IP: %v", err)
		}
		if !ip.IsValid() {
			return nil, status.Error(codes.InvalidArgument, "invalid public IP")
		}
	}

	machines, err := c.store.ListMachines(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list machines: %v", err)
	}
	allocatedSubnets := make([]netip.Prefix, len(machines))
	var allocatedSubnets6 []netip.Prefix
	for i, m := range machines {
		if req.Name != "" && m.Name == req.Name {
			return nil, status.Errorf(codes.AlreadyExists, "machine with name %q already exists", req.Name)
		}
		if req.Network.ManagementIp != nil && req.Network.ManagementIp.Equal(m.Network.ManagementIp) {
			manageIP, _ := req.Network.ManagementIp.ToAddr()
			return nil, status.Errorf(
				codes.AlreadyExists, "machine with management IP %q already exists under the name %q",
				manageIP, m.Name,
			)
		}
		if bytes.Equal(m.Network.PublicKey, req.Network.PublicKey) {
			publicKey := secret.Secret(m.Network.PublicKey)
			return nil, status.Errorf(
				codes.AlreadyExists, "machine with public key %q already exists under the name %q",
				publicKey, m.Name,
			)
		}
		allocatedSubnets[i], _ = m.Network.Subnet.ToPrefix()
		// Machines added by an older daemon version or before IPv6 was enabled don't have an IPv6 subnet.
		if m.Network.Subnet6 != nil {
			if subnet6, pErr := m.Network.Subnet6.ToPrefix(); pErr == nil {
				allocatedSubnets6 = append(allocatedSubnets6, subnet6)
			}
		}
	}

	mid, err := NewMachineID()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "generate machine ID: %v", err)
	}
	name := req.Name
	if name == "" {
		if name, err = NewRandomMachineName(); err != nil {
			return nil, status.Errorf(codes.Internal, "generate machine name: %v", err)
		}
	}
	manageIP := req.Network.ManagementIp
	if manageIP == nil {
		manageIP = pb.NewIP(network.ManagementIP(req.Network.PublicKey))
	}
	// Allocate a subnet for the machine from the cluster network.
	clusterNetwork, err := c.network(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get cluster network: %v", err)
	}
	ipam, err := NewIPAMWithAllocated(clusterNetwork, allocatedSubnets)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "create IPAM manager: %v", err)
	}
	subnet, err := ipam.AllocateSubnetLen(DefaultSubnetBits)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "allocate subnet for machine: %v", err)
	}

	// Allocate an IPv6 subnet for the machine as well if IPv6 is enabled for the cluster.
	clusterNetwork6, err := c.network6(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get cluster IPv6 network: %v", err)
	}
	var subnet6 netip.Prefix
	if clusterNetwork6.IsValid() {
		ipam6, err := NewIPAMWithAllocated(clusterNetwork6, allocatedSubnets6)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "create IPv6 IPAM manager: %v", err)
		}
		if subnet6, err = ipam6.AllocateSubnetLen(network.Subnet6Bits); err != nil {
			return nil, status.Errorf(codes.Internal, "allocate IPv6 subnet for machine: %v", err)
		}
	}

	m := &pb.MachineInfo{
		Id:   mid,
		Name: name,
		Network: &pb.NetworkConfig{
			Subnet:       pb.NewIPPrefix(subnet),
			ManagementIp: manageIP,
			Endpoints:    req.Network.Endpoints,
			PublicKey:    req.Network.PublicKey,
		},
		PublicIp: req.PublicIp,
	}
	if subnet6.IsValid() {
		m.Network.Subnet6 = pb.NewIPPrefix(subnet6)
	}
	// TODO: announce the new machine to the cluster members and achieve consensus.
	//  We should perhaps not proceed if this machine is in a minority partition.
	if err = c.store.CreateMachine(ctx, m); err != nil {
		return nil, status.Errorf(codes.Internal, "create machine: %v", err)
	}
	logAttrs := []any{"id", m.Id, "name", m.Name, "subnet", subnet}
	if subnet6.IsValid() {
		logAttrs = append(logAttrs, "subnet6", subnet6)
	}
	logAttrs = append(logAttrs, "public_key", secret.Secret(m.Network.PublicKey))
	slog.Info("Machine added to the cluster.", logAttrs...)

	resp := &pb.AddMachineResponse{Machine: m}
	return resp, nil
}

func (c *Cluster) network(ctx context.Context) (netip.Prefix, error) {
	var net string
	if err := c.store.Get(ctx, "network", &net); err != nil {
		return netip.Prefix{}, status.Errorf(codes.Internal, "get network from store: %v", err)
	}
	prefix, err := netip.ParsePrefix(net)
	if err != nil {
		return netip.Prefix{}, status.Errorf(codes.Internal, "parse network prefix: %v", err)
	}
	return prefix, nil
}

// network6 returns the IPv6 network of the cluster or the zero prefix if IPv6 is not enabled for the cluster.
func (c *Cluster) network6(ctx context.Context) (netip.Prefix, error) {
	var net string
	if err := c.store.Get(ctx, storeKeyNetwork6, &net); err != nil {
		if errors.Is(err, store.ErrKeyNotFound) {
			return netip.Prefix{}, nil
		}
		return netip.Prefix{}, fmt.Errorf("get IPv6 network from store: %w", err)
	}
	prefix, err := netip.ParsePrefix(net)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("parse IPv6 network prefix: %w", err)
	}
	return prefix, nil
}

// ListMachines lists all machines in the cluster including their membership states.
func (c *Cluster) ListMachines(ctx context.Context, _ *emptypb.Empty) (*pb.ListMachinesResponse, error) {
	if err := c.checkReady(); err != nil {
		return nil, err
	}

	machines, err := c.store.ListMachines(ctx)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}

	states, err := c.corroAdmin.ClusterMembershipStates(true)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get cluster membership states: %v", err)
	}

	members := make([]*pb.MachineMember, len(machines))
	for i, m := range machines {
		// If the machine is not in the cluster membership states or its state is not ALIVE or SUSPECT, it is DOWN.
		// The exception is the current machine which is always UP as it is serving this request.
		state := pb.MachineMember_DOWN
		addr, _ := m.Network.ManagementIp.ToAddr()
		for _, s := range states {
			if s.Addr.Addr().Compare(addr) == 0 {
				switch s.State {
				case corrosion.MembershipStateAlive:
					state = pb.MachineMember_UP
				case corrosion.MembershipStateSuspect:
					state = pb.MachineMember_SUSPECT
				}
				break
			}
		}
		// If the machine is the current machine, it is UP.
		if m.Id == c.machineID {
			state = pb.MachineMember_UP
		}
		members[i] = &pb.MachineMember{
			Machine: m,
			State:   state,
		}
	}

	return &pb.ListMachinesResponse{Machines: members}, nil
}

// RemoveMachine removes a machine from the cluster.
func (c *Cluster) RemoveMachine(ctx context.Context, req *pb.RemoveMachineRequest) (*emptypb.Empty, error) {
	if err := c.checkReady(); err != nil {
		return nil, err
	}

	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "machine ID not set")
	}

	// Cleanup machine containers from the store that could be left if the machine is unavailable
	// removed with --no-reset, or didn't have time to finish propagating changes before resetting.
	if err := c.store.DeleteContainers(ctx, store.DeleteOptions{MachineIDs: []string{req.Id}}); err != nil {
		slog.Error("Failed to delete container records from the cluster store for the machine being removed.",
			"id", req.Id, "err", err)
	}

	if err := c.store.DeleteMachine(ctx, req.Id); err != nil {
		if errors.Is(err, store.ErrMachineNotFound) {
			return nil, status.Errorf(codes.NotFound, "machine not found: %s", req.Id)
		}
		return nil, status.Errorf(codes.Internal, "delete machine from store: %v", err)
	}
	slog.Info("Machine removed from the cluster.", "id", req.Id)

	return &emptypb.Empty{}, nil
}

// MemberRTTs returns the median and standard deviation of round-trip times from this member to each cluster member.
func (c *Cluster) MemberRTTs() ([]corrosion.MemberRTTStats, error) {
	return c.corroAdmin.ClusterMemberRTTs()
}
