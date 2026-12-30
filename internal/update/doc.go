// Package update replaces the running program with a newer release of it, for
// the server and for remote workers.
//
// A release is a set of archives, a SHA256SUMS of them and SHA256SUMS.sig, an
// Ed25519 signature of that file by the key whose public half is compiled into
// the program (see key.go). Nothing is run that the signature does not cover.
// An Updater checks for the release to move to, downloads it beside the running
// binary, waits until the program is idle and swaps the two files; the program
// then shuts down as usual and calls Restart.
//
// A build in a container never replaces itself: the image is what is upgraded.
package update
