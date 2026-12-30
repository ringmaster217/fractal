// Package worker is the worker runtime, shared by built-in and remote workers
// (spec section 9). An Engine registers, takes leases and runs a Handler for
// each, reaching the server through a Transport: HTTP for "fractal worker",
// calls in process for the built-in worker.
package worker
