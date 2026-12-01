//go:build !internal

package cbws

// internalBuild is false in a build without the `internal` tag, which is the
// public provider.
const internalBuild = false
