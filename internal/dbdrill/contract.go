// forge:outbound-io
//
// Package dbdrill restores and inspects a database through Kubernetes and PostgreSQL.
package dbdrill

import (
	"context"
	"log/slog"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// Service runs one restore drill and returns its bounded report.
type Service interface {
	Run(context.Context) Report
}

// Deps supplies the configuration and clients for a restore drill.
type Deps struct {
	Config  Config
	Dynamic dynamic.Interface
	Kube    kubernetes.Interface
	Log     *slog.Logger
}

// New constructs a restore drill without contacting the cluster.
//
// forge:constructor
func New(deps Deps) Service {
	return &Drill{Config: deps.Config, Dynamic: deps.Dynamic, Kube: deps.Kube, Log: deps.Log}
}
