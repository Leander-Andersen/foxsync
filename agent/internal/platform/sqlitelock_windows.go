package platform

// ExclusivelyLocked: Windows cannot be asked without taking a lock. A file the browser keeps to itself fails to be
// read there, which the caller handles.
func ExclusivelyLocked(string) bool { return false }
