//go:build !windows && !darwin

package client

const (
	defaultPlatformUA      = "X11; Linux x86_64"
	defaultPlatformSecChUa = `"Linux"`
)
