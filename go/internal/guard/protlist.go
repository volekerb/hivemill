package guard

// ProtectedMarkers are the path fragments that mark a protected tree for workers (prot.go): edits and writes under
// them are blocked, reads and runs stay allowed. The console's Guardrails page lists them; the slice is a copy.
func ProtectedMarkers() []string { return append([]string(nil), protMarkers...) }

// ProtectedWhy is the reason the guard gives for a protected tree.
func ProtectedWhy() string { return protWhy }
