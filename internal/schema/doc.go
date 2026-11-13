// Package schema extracts the RouterOS command tree through /console/inspect and normalises it
// into the versioned schema the provider and the Nix module are generated from.
//
// A Recorder (REST or SSH) walks the tree with read-only inspect requests and returns a
// Recording, the raw answers in a line-based text form that is kept as test fixtures; Build turns
// a recording into a Schema. The SSH transport runs Script, a RouterOS script that makes the
// whole walk in one session; its output is parsed by Recording.Parse, the same parser that builds
// the committed schema from the recordings under testdata.
package schema
