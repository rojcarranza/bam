// Without a file outside the e2e build tag, go test ./e2e fails with "build
// constraints exclude all Go files", and the gate fails with it whenever the
// test picker reaches this folder.

package e2e
