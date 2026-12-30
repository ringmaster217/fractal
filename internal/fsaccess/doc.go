// Package fsaccess is the server's view of the filesystem it is asked about:
// the four filesystem methods of spec section 7.9 and the path checks of
// storage locations and libraries. It confines every client path to the browse
// roots (--browse-roots) and bounds every disk call.
//
// # Confinement
//
// A client path is resolved one component at a time (resolve.go). Nothing
// outside the roots, and the directories that lead to them, is ever looked at,
// so the answer for a path outside cannot depend on what is there. Never use
// filepath.Clean, Abs or EvalSymlinks on client input: removing ".." by name is
// wrong after a symlink. After resolving, open and stat through os.Root.
//
// # Bounded calls
//
// A call on a dead network mount can block for ever and cannot be cancelled.
// Every disk access made for a request or in the background goes through Do
// (guard.go), which stops waiting after a timeout and never has two goroutines
// for one key.
package fsaccess
