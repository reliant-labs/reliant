package middleware

// Policy is the scaffolded auth policy beside forge's procedures_gen.go: the
// package is forge's generated middleware package, so it needs no contract.go.
type Policy struct{}

func (p *Policy) Allow(procedure string) bool {
	_, open := UnauthenticatedProcedures[procedure]
	return open
}
