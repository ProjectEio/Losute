//go:build !windows

package inventory

import "context"

// Watch is a no-op outside Windows; Android delivers network change callbacks via JNI.
func Watch(context.Context, func()) {}
