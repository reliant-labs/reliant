// Package baostore owns the writer's authenticated OpenBao API boundary.
//
//forge:outbound-io
package baostore

import "context"

// Service is the policy and authentication API used by the grant writer.
type Service interface {
	Login(context.Context, string, string, string) (LoginAuth, error)
	Do(context.Context, string, string, map[string]any, any) error
	Read(context.Context, string) (map[string]any, error)
	List(context.Context, string) ([]string, error)
	Write(context.Context, string, map[string]any) error
	Remove(context.Context, string) error
	AuthMounts(context.Context) ([]string, error)
	Close()
}

// Deps holds the adapter's configuration.
type Deps struct {
	Config StoreConfig
}

// StoreConfig is how the writer reaches and logs in to OpenBao.
type StoreConfig struct {
	// Address is the store's base URL. https, except on loopback.
	Address string `json:"address"`
	CAFile  string `json:"ca_file,omitempty"`
	// AuthMount and Role are the writer's own login.
	AuthMount string `json:"auth_mount,omitempty"`
	Role      string `json:"role,omitempty"`
	// JWTFile is the projected service-account token, re-read on every login.
	JWTFile string `json:"jwt_file"`
}
