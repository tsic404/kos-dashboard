package backend

import (
	"fmt"
	"log/slog"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/tsic404/kosd/pkg/write"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// Build wires the private endpoint and the native entry controller the command
// serves (KOSD-C-106, KOSD-C-107). It lives beside the pieces it wires so a
// unit test can hold the assembly to the same identity and scope rules as the
// endpoint itself.
func Build(cfg ServerConfig, kubeconfig string, logger *slog.Logger) (*Server, error) {
	config, err := clusterConfig(kubeconfig)
	if err != nil {
		return nil, err
	}
	config.UserAgent = dock.Identifier + "/" + dock.EntryControllerID
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("kos-dashboard controller backend: build the native client: %w", err)
	}
	return BuildWithClient(cfg, client, logger)
}

// BuildWithClient wires the entry controller onto a native dynamic client and
// serves it from the private endpoint. The writer carries the declared scope,
// so the controller writes this package's own API group alone (KOSD-C-20).
func BuildWithClient(cfg ServerConfig, client dynamic.Interface, logger *slog.Logger) (*Server, error) {
	if client == nil {
		return nil, fmt.Errorf("kos-dashboard controller backend: the native client is required")
	}
	controllers := dock.Declaration().Contributions.Controllers
	controller := dock.NewController(dock.Config{
		Dynamic: client,
		Writer: &write.Writer{
			Dynamic: client,
			Resources: map[schema.GroupKind]string{
				{Group: dock.APIGroup, Kind: dock.EntryKind}: dock.EntryResource,
			},
			Scope: controllers[0].Scope.Admit(),
		},
	})
	return NewServer(cfg, ControllerRunner{Controller: controller}, logger)
}

// clusterConfig reads the in-cluster identity unless a kubeconfig is named.
func clusterConfig(kubeconfig string) (*rest.Config, error) {
	if kubeconfig != "" {
		config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
		if err != nil {
			return nil, fmt.Errorf("kos-dashboard controller backend: read kubeconfig %s: %w", kubeconfig, err)
		}
		return config, nil
	}
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("kos-dashboard controller backend: read the in-cluster identity: %w", err)
	}
	return config, nil
}
