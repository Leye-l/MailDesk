//go:build !windows

package main

func decodeCharsetBytes(charset string, data []byte) (string, bool) {
	return "", false
}
