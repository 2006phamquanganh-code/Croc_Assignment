package cli

// The project's EC2 relay lets normal builds connect without client setup.
// Update this endpoint if the instance's public address changes.
// Release-specific builds can also override it with go build -ldflags -X.
var bundledMediaRelayAddress = "16.178.131.167:9009"

// Optional shared admission credential for release-specific builds via -X.
// Keep real credentials out of source. A credential in a distributed binary
// is readable by its users.
var bundledMediaRelayPassword string
