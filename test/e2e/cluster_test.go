package e2e

import (
	"context"
	"errors"
	"maps"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/network"
	dockerclient "github.com/docker/docker/client"
	"github.com/google/uuid"
	"github.com/psviderski/uncloud/api/pb"
	"github.com/psviderski/uncloud/hub/tunnel/tunneltest"
	"github.com/psviderski/uncloud/internal/grpcversion"
	"github.com/psviderski/uncloud/internal/ucind"
	"github.com/psviderski/uncloud/pkg/api"
	"github.com/psviderski/uncloud/pkg/client"
	"github.com/psviderski/uncloud/pkg/distlock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func createTestCluster(
	t *testing.T, name string, opts ucind.CreateClusterOptions, waitReady bool,
) (ucind.Cluster, *ucind.Provisioner) {
	dockerCli, err := dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
	require.NoError(t, err)

	p := ucind.NewProvisioner(dockerCli, nil)
	ctx := context.Background()

	// Use the existing cluster if specified by the environment variable.
	envName := os.Getenv("TEST_CLUSTER_NAME")
	if envName != "" {
		c, err := p.InspectCluster(ctx, envName)
		if err == nil {
			if waitReady {
				require.NoError(t, p.WaitClusterReady(ctx, c, 90*time.Second))
				require.NoError(t, p.WaitClusterMeshReady(ctx, c, 90*time.Second))
			}
			return c, p
		}
		if !errors.Is(err, ucind.ErrNotFound) {
			require.NoError(t, err)
		}
	}

	// Remove the cluster if it already exists. It could be left from a previous interrupted test run.
	require.NoError(t, p.RemoveCluster(ctx, name))

	c, err := p.CreateCluster(ctx, name, opts)
	require.NoError(t, err)
	assert.Equal(t, name, c.Name)
	assert.Len(t, c.Machines, opts.Machines)
	for _, m := range c.Machines {
		assert.NotEmpty(t, m.ID)
	}

	t.Cleanup(func() {
		require.NoError(t, p.RemoveCluster(ctx, name))
	})

	if waitReady {
		require.NoError(t, p.WaitClusterReady(ctx, c, 90*time.Second))
		require.NoError(t, p.WaitClusterMeshReady(ctx, c, 90*time.Second))
	}

	return c, p
}

func TestClusterLifecycle(t *testing.T) {
	t.Parallel()

	name := "ucind-test.cluster-lifecycle"
	ctx := context.Background()
	c, p := createTestCluster(t, name, ucind.CreateClusterOptions{Machines: 3}, false)

	t.Run("each machine reconciled cluster store", func(t *testing.T) {
		var err error
		// Create a client for each machine and wait for it to be ready.
		clients := make([]*client.Client, len(c.Machines))
		for i, m := range c.Machines {
			clients[i], err = m.Connect(ctx)
			require.NoError(t, err)
			//goland:noinspection GoDeferInLoop
			defer clients[i].Close()
		}

		// Any machine should work as a cluster API endpoint, e.g. be able to list all machines in the cluster.
		for i, cli := range clients {
			// Wait for the machine to reconcile the cluster store.
			require.Eventually(t, func() bool {
				machines, err := cli.ListMachines(ctx, nil)
				if err != nil {
					// Unavailable "machine is not ready to serve cluster requests" is expected until
					// the store is reconciled.
					if s, ok := status.FromError(err); ok && s.Code() == codes.Unavailable {
						return false
					}
					require.NoError(t, err)
				}

				if len(machines) != 3 {
					return false
				}

				for _, m := range machines {
					if pb.MachineMember_UP != m.State {
						return false
					}
				}

				return true
			}, 30*time.Second, 50*time.Millisecond, "cluster store not reconciled on machine #%d", i+1)
		}
	})
	require.NoError(t, p.WaitClusterMeshReady(ctx, c, 90*time.Second))

	t.Run("inspect", func(t *testing.T) {
		cluster, err := p.InspectCluster(ctx, name)
		require.NoError(t, err)

		assert.Equal(t, name, cluster.Name)
		assert.Len(t, cluster.Machines, 3)
		for _, m := range cluster.Machines {
			assert.NotEmpty(t, m.ID)
			assert.True(t, strings.HasPrefix(m.Name, "machine-"))
		}
	})

	t.Run("distributed lock", func(t *testing.T) {
		cli0, err := c.Machines[0].Connect(ctx)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, cli0.Close())
		})

		cli1, err := c.Machines[1].Connect(ctx)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, cli1.Close())
		})

		firstLocker, err := cli0.NewLocker(distlock.Config{})
		require.NoError(t, err)
		secondLocker, err := cli1.NewLocker(distlock.Config{})
		require.NoError(t, err)

		acquire := func(locker *distlock.Locker) (*distlock.Lease, error) {
			acquireCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			return locker.Acquire(acquireCtx, "e2e-lock")
		}
		release := func(lease *distlock.Lease) {
			t.Helper()
			if lease.Context().Err() != nil {
				return
			}
			releaseCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			require.NoError(t, lease.Release(releaseCtx))
		}

		firstLease, err := acquire(firstLocker)
		require.NoError(t, err)
		t.Cleanup(func() {
			release(firstLease)
		})

		contendingCtx, cancelContending := context.WithTimeout(ctx, 500*time.Millisecond)
		contendingLease, err := secondLocker.Acquire(contendingCtx, "e2e-lock")
		cancelContending()
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Nil(t, contendingLease)

		release(firstLease)

		secondLease, err := acquire(secondLocker)
		require.NoError(t, err)
		t.Cleanup(func() {
			release(secondLease)
		})
	})

	t.Run("Caddy storage replication", func(t *testing.T) {
		clients := make([]*client.Client, len(c.Machines))
		for i, m := range c.Machines {
			cli, err := m.Connect(ctx)
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, cli.Close())
			})
			clients[i] = cli
		}

		storeVersion := func(clis ...*client.Client) api.StoreVersion {
			t.Helper()
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()

			version := make(api.StoreVersion)
			for _, cli := range clis {
				resp, err := cli.MachineClient.InspectMachine(callCtx, nil)
				require.NoError(t, err)
				require.Len(t, resp.Machines, 1)
				m := resp.Machines[0]
				require.Len(t, m.StoreVersion, 3)
				version.MergeMax(m.StoreVersion)
			}
			return version
		}
		waitForStoreVersion := func(cli *client.Client, version api.StoreVersion) {
			t.Helper()
			waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			err := cli.WaitForStoreVersion(waitCtx, version)
			require.NoError(t, err)
		}

		prefix := "e2e/caddy-storage/" + uuid.NewString()
		key := prefix + "/key/path"
		otherKey := prefix + "/other-key"

		// Keep reused test clusters clean if an assertion stops the test before its explicit deletes.
		t.Cleanup(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = clients[0].Caddy.Storage.Delete(cleanupCtx, &pb.DeleteCaddyStorageRequest{Key: prefix})
			_, _ = clients[1].Caddy.Storage.Delete(cleanupCtx, &pb.DeleteCaddyStorageRequest{Key: prefix})
		})

		// Create and overwrite a key on the first machine before waiting for replication.
		var updatedAt time.Time
		for _, value := range [][]byte{[]byte("test-value"), []byte("replacement-value")} {
			_, err := clients[0].Caddy.Storage.Store(ctx, &pb.StoreCaddyStorageRequest{Key: key, Value: value})
			require.NoError(t, err)

			// A Load through another machine must find the value on the machine that accepted the local write,
			// regardless of whether Corrosion has replicated it to the other machines yet.
			loadResp, err := clients[1].Caddy.Storage.Load(client.ProxySingleMachineContext(ctx, c.Machines[0].ID),
				&pb.LoadCaddyStorageRequest{Key: key})
			require.NoError(t, err)
			require.Equal(t, value, loadResp.Value)
			require.NoError(t, loadResp.UpdatedAt.CheckValid())
			modified := loadResp.UpdatedAt.AsTime()
			require.False(t, modified.IsZero(), "Stored value should have a valid updated_at timestamp")
			if !updatedAt.IsZero() {
				// Back-to-back writes can have the same timestamp.
				require.False(t, modified.Before(updatedAt), "Overwriting a value should not move updated_at backwards")
			}
			updatedAt = modified
		}

		// Write a distinct key on the second machine, then capture the combined store version from both machines.
		otherValue := []byte("second-value")
		_, err := clients[1].Caddy.Storage.Store(ctx, &pb.StoreCaddyStorageRequest{Key: otherKey, Value: otherValue})
		require.NoError(t, err)
		version := storeVersion(clients[0], clients[1])
		values := map[string][]byte{key: []byte("replacement-value"), otherKey: otherValue}

		// On each machine, wait for the store version to be reached, then verify that the final values are readable
		// and that the Stat and List endpoints return the expected results.
		for _, cli := range clients {
			waitForStoreVersion(cli, version)

			// Both final values must be readable locally as soon as the wait returns.
			for k, v := range values {
				resp, err := cli.Caddy.Storage.Load(ctx, &pb.LoadCaddyStorageRequest{Key: k})
				require.NoError(t, err)
				assert.Equal(t, v, resp.Value)
				require.NoError(t, resp.UpdatedAt.CheckValid())
				if k == key {
					assert.True(t, resp.UpdatedAt.AsTime().Equal(updatedAt))
				}

				statResp, err := cli.Caddy.Storage.Stat(ctx, &pb.StatCaddyStorageRequest{Key: k})
				require.NoError(t, err)
				assert.Equal(t, k, statResp.Key)
				assert.True(t, statResp.UpdatedAt.AsTime().Equal(resp.UpdatedAt.AsTime()))
				assert.EqualValues(t, len(v), statResp.Size)
				assert.True(t, statResp.IsTerminal)
			}

			// A path with descendants should exist as a directory even though no value is stored at that key.
			statResp, err := cli.Caddy.Storage.Stat(ctx, &pb.StatCaddyStorageRequest{Key: prefix + "/key"})
			require.NoError(t, err)
			assert.Equal(t, prefix+"/key", statResp.Key)
			assert.Nil(t, statResp.UpdatedAt)
			assert.EqualValues(t, 0, statResp.Size)
			assert.False(t, statResp.IsTerminal)

			listResp, err := cli.Caddy.Storage.List(ctx, &pb.ListCaddyStorageRequest{Prefix: prefix, Recursive: true})
			require.NoError(t, err)
			assert.Equal(t, []string{prefix + "/key", key, otherKey}, listResp.Keys)

			// A non-recursive list should only return the immediate child keys.
			listResp, err = cli.Caddy.Storage.List(ctx, &pb.ListCaddyStorageRequest{Prefix: prefix, Recursive: false})
			require.NoError(t, err)
			assert.Equal(t, []string{prefix + "/key", otherKey}, listResp.Keys)
		}

		// Delete through one machine. The deletion must reach the other replicas through Corrosion.
		_, err = clients[2].Caddy.Storage.Delete(ctx, &pb.DeleteCaddyStorageRequest{Key: prefix})
		require.NoError(t, err)
		version = storeVersion(clients[2])

		for _, cli := range clients {
			waitForStoreVersion(cli, version)

			for k := range values {
				_, err = cli.Caddy.Storage.Load(ctx, &pb.LoadCaddyStorageRequest{Key: k})
				assert.Equal(t, codes.NotFound, status.Code(err))
				_, err = cli.Caddy.Storage.Stat(ctx, &pb.StatCaddyStorageRequest{Key: k})
				assert.Equal(t, codes.NotFound, status.Code(err))
			}
			_, err = cli.Caddy.Storage.List(ctx, &pb.ListCaddyStorageRequest{Prefix: prefix, Recursive: true})
			assert.Equal(t, codes.NotFound, status.Code(err))

			// Delete is idempotent on each machine.
			_, err = cli.Caddy.Storage.Delete(ctx, &pb.DeleteCaddyStorageRequest{Key: prefix})
			require.NoError(t, err)
		}
	})

	t.Run("wait for store version edge cases", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()

		cli, err := c.Machines[0].Connect(ctx)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, cli.Close())
		})

		resp, err := cli.MachineClient.InspectMachine(ctx, &emptypb.Empty{})
		require.NoError(t, err)
		version := resp.Machines[0].StoreVersion
		require.Len(t, version, 3)

		t.Run("already satisfied vector", func(t *testing.T) {
			err := cli.WaitForStoreVersion(ctx, version)
			require.NoError(t, err)
		})

		t.Run("empty vector", func(t *testing.T) {
			err := cli.WaitForStoreVersion(ctx, nil)
			require.NoError(t, err)
		})

		t.Run("zero version for unknown actor", func(t *testing.T) {
			err := cli.WaitForStoreVersion(ctx, api.StoreVersion{uuid.NewString(): 0})
			require.NoError(t, err)
		})

		t.Run("invalid actor UUID", func(t *testing.T) {
			err := cli.WaitForStoreVersion(ctx, api.StoreVersion{"not-a-uuid": 1})
			require.Equal(t, codes.InvalidArgument, status.Code(err))
		})

		t.Run("unknown actor times out", func(t *testing.T) {
			waitCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			defer cancel()

			// Background writes cannot satisfy a target for an actor that does not exist.
			err := cli.WaitForStoreVersion(waitCtx, api.StoreVersion{uuid.NewString(): 1})
			require.Equal(t, codes.DeadlineExceeded, status.Code(err))
		})

		t.Run("partially satisfied vector times out", func(t *testing.T) {
			waitCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			defer cancel()

			minVersion := maps.Clone(version)
			minVersion[uuid.NewString()] = 1
			err := cli.WaitForStoreVersion(waitCtx, minVersion)
			require.Equal(t, codes.DeadlineExceeded, status.Code(err))
		})

		t.Run("cancel pending wait", func(t *testing.T) {
			waitCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			timer := time.AfterFunc(500*time.Millisecond, cancel)
			defer timer.Stop()

			err := cli.WaitForStoreVersion(waitCtx, api.StoreVersion{uuid.NewString(): 1})
			require.Equal(t, codes.Canceled, status.Code(err))
		})
	})

	t.Run("gRPC version check", func(t *testing.T) {
		cli, err := c.Machines[0].Connect(ctx)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, cli.Close())
		})

		// A connection without the version interceptors acts like a client that predates version checks.
		oldConn, err := grpc.NewClient(
			c.Machines[0].APIAddress.String(), grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, oldConn.Close())
		})
		oldClient := pb.NewMachineClient(oldConn)

		assertVersionCheckFailed := func(t *testing.T, err error, msg string) {
			t.Helper()
			require.Error(t, err)
			st := status.Convert(err)
			assert.Equal(t, codes.FailedPrecondition, st.Code(), st.Message())
			assert.Contains(t, st.Message(), msg)
		}

		t.Run("reject unary request from old client", func(t *testing.T) {
			_, err := oldClient.Inspect(ctx, &emptypb.Empty{})
			assertVersionCheckFailed(t, err, "client version is below minimum")
		})

		t.Run("reject streaming request from old client", func(t *testing.T) {
			stream, err := oldClient.MachineLogs(ctx, &pb.LogsRequest{})
			require.NoError(t, err)
			_, err = stream.Recv()
			assertVersionCheckFailed(t, err, "client version is below minimum")
		})

		t.Run("reject request that requires newer daemon", func(t *testing.T) {
			reqCtx := grpcversion.WithMinServerVersion(ctx, "1000.0.0")
			_, err := cli.MachineClient.Inspect(reqCtx, &emptypb.Empty{})
			assertVersionCheckFailed(t, err, "below client's minimum required version 1000.0.0")
		})

		t.Run("accept request proxied to another machine", func(t *testing.T) {
			reqCtx := client.ProxySingleMachineContext(ctx, c.Machines[1].ID)
			var header metadata.MD
			info, err := cli.MachineClient.Inspect(reqCtx, &emptypb.Empty{}, grpc.Header(&header))
			require.NoError(t, err)
			assert.Equal(t, c.Machines[1].ID, info.Id)
			// Clients up to v0.22.0 warn if the daemon version header is missing.
			assert.NotEmpty(t, header.Get(grpcversion.MetadataKeyServerVersion))
		})
	})

	t.Run("Hub connection", func(t *testing.T) {
		hub, endpoint := startFakeHub(t, ctx, c.Name)
		connectOpts := client.ConnectHubOptions{Endpoint: endpoint}

		cli, err := c.Machines[0].Connect(ctx)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, cli.Close())
		})

		waitTunnels := func(opts client.WaitHubTunnelOptions) {
			t.Helper()
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			for _, m := range c.Machines {
				require.NoError(t, cli.WaitHubTunnel(ctx, m.ID, opts), "machine %s", m.Name)
			}
		}
		inspectTunnel := func(machineID string) (*pb.HubTunnel, error) {
			stream, err := cli.MachineClient.InspectHubTunnel(
				client.ProxySingleMachineContext(ctx, machineID), &pb.InspectHubTunnelRequest{})
			if err != nil {
				return nil, err
			}
			return stream.Recv()
		}

		_, err = cli.InspectHubConnection(ctx)
		require.ErrorIs(t, err, api.ErrNotFound)

		_, err = cli.ConnectHub(ctx, "invalid-token", connectOpts)
		assert.Equal(t, codes.Unauthenticated, status.Code(err), err)
		_, err = cli.InspectHubConnection(ctx)
		require.ErrorIs(t, err, api.ErrNotFound, "failed connection must not be stored")

		conn, err := cli.ConnectHub(ctx, hub.IssueToken("hub-cluster-1"), connectOpts)
		require.NoError(t, err)
		assert.Equal(t, "hub-cluster-1", conn.ClusterId)
		assert.Equal(t, endpoint, conn.Endpoint)

		waitTunnels(client.WaitHubTunnelOptions{ClusterID: "hub-cluster-1"})
		for _, m := range c.Machines {
			assert.True(t, hub.Connected(m.ID), "machine %s must have an open tunnel", m.Name)
		}

		// Hub has read-only access to the cluster through the tunnel of any machine.
		apiConn, err := hub.APIConn(ctx, c.Machines[1].ID)
		require.NoError(t, err)
		resp, err := pb.NewClusterClient(apiConn).ListMachines(ctx, &emptypb.Empty{})
		require.NoError(t, err)
		assert.Len(t, resp.Machines, 3)
		_, err = pb.NewClusterClient(apiConn).RemoveMachine(ctx, &pb.RemoveMachineRequest{Id: c.Machines[2].ID})
		assert.Equal(t, codes.PermissionDenied, status.Code(err), err)

		_, err = cli.ConnectHub(ctx, hub.IssueToken("hub-cluster-1"), connectOpts)
		assert.Equal(t, codes.AlreadyExists, status.Code(err), err)

		// A machine reopens its tunnel after Hub closes it. Hub accepts a machine it doesn't know, like a machine
		// added after the cluster connected, if another machine of the cluster lists it through its tunnel.
		hub.ForgetMachine("hub-cluster-1", c.Machines[2].ID)
		hub.Drop(c.Machines[2].ID)
		assert.Eventually(t, func() bool {
			tun, err := inspectTunnel(c.Machines[2].ID)
			return err == nil && tun.State == pb.HubTunnel_CONNECTED && tun.LastError != ""
		}, 30*time.Second, 100*time.Millisecond, "machine didn't reopen the tunnel")

		disconnected, err := cli.DisconnectHub(ctx)
		require.NoError(t, err)
		assert.Equal(t, "hub-cluster-1", disconnected.ClusterId)

		waitTunnels(client.WaitHubTunnelOptions{ClusterID: "hub-cluster-1", Close: true})
		for _, m := range c.Machines {
			tun, err := inspectTunnel(m.ID)
			require.NoError(t, err)
			assert.Equal(t, pb.HubTunnel_INACTIVE, tun.State)
			assert.Empty(t, tun.ClusterId)
			assert.Eventually(t, func() bool { return !hub.Connected(m.ID) }, 10*time.Second, 100*time.Millisecond)
		}

		_, err = cli.DisconnectHub(ctx)
		require.ErrorIs(t, err, api.ErrNotFound)

		// The cluster can connect again with a new token.
		_, err = cli.ConnectHub(ctx, hub.IssueToken("hub-cluster-2"), connectOpts)
		require.NoError(t, err)
		waitTunnels(client.WaitHubTunnelOptions{ClusterID: "hub-cluster-2"})

		_, err = cli.DisconnectHub(ctx)
		require.NoError(t, err)
	})

	t.Run("remove", func(t *testing.T) {
		err := p.RemoveCluster(ctx, name)
		require.NoError(t, err)

		_, err = p.InspectCluster(ctx, name)
		require.ErrorIs(t, err, ucind.ErrNotFound)
	})
}

// startFakeHub starts a fake Hub that the machines of the ucind cluster can reach and returns its endpoint
// for the machines.
func startFakeHub(t *testing.T, ctx context.Context, clusterName string) (*tunneltest.Hub, string) {
	t.Helper()

	// Docker Desktop and OrbStack forward host.docker.internal from containers to the host's localhost.
	if runtime.GOOS != "linux" {
		hub := tunneltest.NewHub(t)
		_, port, err := net.SplitHostPort(hub.Addr())
		require.NoError(t, err)
		return hub, "http://" + net.JoinHostPort("host.docker.internal", port)
	}

	// On Linux, containers reach the host through the gateway of their Docker network.
	dockerCli, err := dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
	require.NoError(t, err)
	defer dockerCli.Close()

	nw, err := dockerCli.NetworkInspect(ctx, clusterName, network.InspectOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, nw.IPAM.Config, "cluster network has no IPAM config")
	gateway := nw.IPAM.Config[0].Gateway
	require.NotEmpty(t, gateway, "cluster network has no gateway")

	hub := tunneltest.NewHubWithOptions(t, tunneltest.Options{ListenAddr: net.JoinHostPort(gateway, "0")})
	return hub, hub.Endpoint()
}
