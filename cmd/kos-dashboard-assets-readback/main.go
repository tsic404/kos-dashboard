// Command kos-dashboard-assets-readback runs the asset TLS readback loop under
// the installation's dedicated kos-dashboard-assets-readback identity.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/assetsreadback"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const serviceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	os.Exit(run(ctx, os.Args[1:], os.Stderr, logger))
}

// run parses flags and runs the reconcile loop. It returns 0 for success or a
// requested help, 2 for an unusable invocation, and 1 for a configuration or
// runtime failure.
func run(ctx context.Context, args []string, output io.Writer, logger *slog.Logger) int {
	return runWith(ctx, args, output, logger, buildClient)
}

// runWith takes the client builder so a test can exercise flag handling and
// the loop lifecycle without a control plane.
func runWith(ctx context.Context, args []string, output io.Writer, logger *slog.Logger,
	build func(kubeconfig string) (kubernetes.Interface, error)) int {
	flags := flag.NewFlagSet("kos-dashboard-assets-readback", flag.ContinueOnError)
	flags.SetOutput(output)
	namespace := flags.String("namespace", "", "namespace holding the asset Secret, Service and readback ConfigMap; empty uses the service account namespace")
	kubeconfig := flags.String("kubeconfig", "", "kubeconfig path; empty uses the in-cluster identity")
	interval := flags.Duration("interval", 2*time.Second, "readback reconcile interval")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	resolvedNamespace, err := resolveNamespace(*namespace, serviceAccountNamespaceFile)
	if err != nil {
		logger.Error("asset TLS readback namespace configuration failed", "error", err)
		return 1
	}
	client, err := build(*kubeconfig)
	if err != nil {
		logger.Error("asset TLS readback client configuration failed", "error", err)
		return 1
	}
	reconciler, err := assetsreadback.New(assetsreadback.Config{
		Client:    client,
		Namespace: resolvedNamespace,
		Logger:    logger,
	})
	if err != nil {
		logger.Error("asset TLS readback configuration failed", "error", err)
		return 1
	}
	if err := reconciler.Run(ctx, *interval); err != nil {
		logger.Error("asset TLS readback stopped with an error", "error", err)
		return 1
	}
	return 0
}

func resolveNamespace(flagValue, serviceAccountFile string) (string, error) {
	if namespace := strings.TrimSpace(flagValue); namespace != "" {
		return namespace, nil
	}
	data, err := os.ReadFile(serviceAccountFile)
	if err != nil {
		return "", fmt.Errorf("read service account namespace: %w", err)
	}
	namespace := strings.TrimSpace(string(data))
	if namespace == "" {
		return "", fmt.Errorf("service account namespace file %s is empty", serviceAccountFile)
	}
	return namespace, nil
}

func buildClient(kubeconfig string) (kubernetes.Interface, error) {
	var config *rest.Config
	var err error
	if kubeconfig != "" {
		config, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
	} else {
		config, err = rest.InClusterConfig()
	}
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(config)
}
