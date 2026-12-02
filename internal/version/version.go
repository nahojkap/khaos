// Package version is the version of this build, set at link time. Infrastructure images
// carry the same one in their org.opencontainers.image.version label.
package version

// Version is set with -ldflags -X: "X.Y.Z", or "0.0.0-dev+<commit>" for a development build.
var Version = "0.0.0-dev"
