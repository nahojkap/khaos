// Package errs is the one error type khaos shows its user: what failed, why, and what to
// do about it, with the exit code.
//
// Lower-level packages return plain wrapped errors; the command layer turns them into an
// *Error where it knows the context (which host, node or file). Only main exits.
//
// Invariant: secrets are never in an error or its cause. Values are redacted
// (util.Redact, model.Secret) before an error is made from them.
package errs
