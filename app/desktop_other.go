//go:build !windows

package main

// Other systems keep the local HTTP UI and command-line shutdown behavior.
func desktop(string, <-chan struct{}, func()) error { return nil }
