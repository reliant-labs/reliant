package varscompat

// Deprecated: Use GetVitalsTotalsColumns for a fresh slice.
var VitalsTotalsColumns = GetVitalsTotalsColumns()

// Deprecated: Use GetVitalsTableColumns for a fresh slice.
var VitalsTableColumns = GetVitalsTableColumns()

func GetVitalsTotalsColumns() []string { return []string{"service"} }
func GetVitalsTableColumns() []string  { return []string{"service", "key"} }

var Ordinary = GetVitalsTotalsColumns() // want "exported package variable Ordinary"

// Deprecated: This global is obsolete.
var DeprecatedOnly = GetVitalsTotalsColumns() // want "exported package variable DeprecatedOnly"

// Deprecated: Use GetWrong for a fresh slice.
var Wrong = GetVitalsTotalsColumns() // want "exported package variable Wrong"

// Deprecated: Use GetUninitialized for a fresh slice.
var Uninitialized []string // want "exported package variable Uninitialized"

// Deprecated: Use GetGrouped for a fresh slice.
var (
	Grouped = GetGrouped() // want "exported package variable Grouped"

	// Deprecated: Use GetScoped for a fresh slice.
	Scoped  = GetScoped()
	Sibling = GetScoped() // want "exported package variable Sibling"
)

func GetGrouped() []string { return nil }
func GetScoped() []string  { return nil }

// Deprecated: Use GetFirst for a fresh slice.
var First, Second = GetFirst(), GetFirst() // want "exported package variable Second"

func GetFirst() []string { return nil }

// Mentioning Deprecated: Use GetNotDeprecated is not a deprecation paragraph.
var NotDeprecated = GetNotDeprecated() // want "exported package variable NotDeprecated"

func GetNotDeprecated() []string { return nil }

// Deprecated: Use GetWithArg for a fresh slice.
var WithArg = GetWithArg(1) // want "exported package variable WithArg"

func GetWithArg(int) []string { return nil }

// Deprecated: Use GetFunctionVar for a fresh slice.
var FunctionVar = GetFunctionVar() // want "exported package variable FunctionVar"

var GetFunctionVar = func() []string { return nil } // want "exported package variable GetFunctionVar"
