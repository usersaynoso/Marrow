//go:build !unix

package backup

// SameOwner does nothing here: files belong to the user who runs Marrow.
func SameOwner(path, like string) {}
