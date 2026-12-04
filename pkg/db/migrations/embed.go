// Package migrations holds the SQL migrations for each service. The files are
// embedded so a service can migrate itself at startup, without a separate
// release artefact that could drift from the binary.
package migrations

import (
	"embed"
	"fmt"
	"io/fs"
)

//go:embed dispatch/*.sql notification/*.sql tracking/*.sql
var files embed.FS

// Dispatch returns the dispatch service's migrations.
func Dispatch() fs.FS { return serviceFS("dispatch") }

// Notification returns the notification service's migrations.
func Notification() fs.FS { return serviceFS("notification") }

// Tracking returns the tracking service's migrations (Timescale database).
func Tracking() fs.FS { return serviceFS("tracking") }

func serviceFS(service string) fs.FS {
	sub, err := fs.Sub(files, service)
	if err != nil {
		// Only reachable if the embed pattern above stops matching the
		// directory, which is a build-time mistake: the binary would then start
		// with no migrations at all, so fail loudly rather than silently.
		panic(fmt.Sprintf("migrations: embed %q: %v", service, err))
	}
	return sub
}
