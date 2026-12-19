// Package db is reliant's database component: opening the pools (Open, the
// session pool, OpenReadOnly for tooling), the migrator, the core aliases and
// sentinels callers name through it, the credential sealing around the stores,
// and the test harness (TestDB).
//
// There is no repository facade. Every statement reliant runs is in
// internal/store, the forge ORM's package (forge.yaml database.orm.package):
// the generated entities and stores plus the hand _repo_ext.go queries, each
// taking forge's handle, orm.Context. Transactions are forge's
// (orm.Client.RunTx), and the process's one client is the app's ORM node.
//
// This package declares no interface over the database. Declare the role you
// need where you need it: a consumer lists the methods it calls in its own
// package (deps.go, contract.go, or beside the function that takes it).
// The query rules are in SCHEMA.md.
package db
