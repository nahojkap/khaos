// Package version is the version of this build, set at link time. Infrastructure images
// carry the same one in their org.opencontainers.image.version label.
//
// A release build also knows its infrastructure images: where they are (Registry) and
// each one's digest. khaos runs those, by digest, so a verified binary only ever runs the
// images it was released with: no tag can be moved under it. A development build runs
// what 'make images' builds, by name.
package version

import "strings"

// Version is set with -ldflags -X: "X.Y.Z", or "0.0.0-dev+<commit>" for a development build.
var Version = "0.0.0-dev"

// Registry is where a release's images are, "ghcr.io/OWNER"; empty in a development build.
// Set with -ldflags -X, as is digests: "controller=sha256:…,nodemgr=sha256:…,…".
var (
	Registry = ""
	digests  = ""
)

// Infrastructure are the images that are khaos itself, by their short names.
var Infrastructure = []string{"controller", "nodemgr", "proxy", "wg"}

// Released says whether this is a release build: it runs its registry's images.
func Released() bool { return Registry != "" }

// Image is the reference of the infrastructure image name ("nodemgr"): in a release, its
// registry's, by digest; in a development build, khaos-NAME:latest, as 'make images'
// tags it.
func Image(name string) string {
	if !Released() {
		return "khaos-" + name + ":latest"
	}
	for _, kv := range strings.Split(digests, ",") {
		if k, d, ok := strings.Cut(kv, "="); ok && k == name && d != "" {
			return Registry + "/khaos-" + name + "@" + d
		}
	}
	return Registry + "/khaos-" + name + ":" + Version // a release without its digest: its tag
}

// NodeImage is the default node image: khaos-node has releases of its own, so it's
// chosen by tag, the newest by default.
func NodeImage() string {
	if !Released() {
		return "khaos-node:latest"
	}
	return Registry + "/khaos-node:latest"
}

// ImageFix is what to do about an image khaos can't use (ref: one that isn't here, ""
// for one of another version). In a development build that's dev ('make images'). A
// release pulls its own images, so ref was chosen with setting (an *_IMAGE in
// khaos.conf, or --image): get that one, or leave it out.
func ImageFix(ref, setting string, dev ...string) []string {
	if !Released() {
		return dev
	}
	fix := []string{"leave out " + setting + " to run this release's own"}
	if ref != "" {
		fix = append([]string{"build or pull " + ref}, fix...)
	}
	return fix
}

// Arg starts every command sent to a node manager's gate: Arg, then the sender's
// version. The gate takes both off and refuses a sender it isn't Compatible with.
const Arg = "--khaos-version"

// Stated is args as a node manager's gate takes them: this khaos's version first.
func Stated(args []string) []string { return append([]string{Arg, Version}, args...) }

// Compatible says whether khaos a and b may talk to each other: the same X.Y (a patch
// release changes nothing either relies on). Development builds are 0.0.
func Compatible(a, b string) bool {
	x, y := minor(a), minor(b)
	return x != "" && x == y
}

// minor is X.Y of "X.Y.Z…"; "" if v isn't a version.
func minor(v string) string {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" || strings.Trim(parts[0]+parts[1], "0123456789") != "" {
		return ""
	}
	return parts[0] + "." + parts[1]
}
