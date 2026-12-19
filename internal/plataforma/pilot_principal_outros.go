//go:build !darwin

package plataforma

// RodarPrincipal só faz algo no macOS, onde o AppKit exige a thread
// principal. Nos outros sistemas apenas executa f.
func RodarPrincipal(f func() int) int { return f() }
