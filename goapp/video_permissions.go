package main

import "github.com/egoist/mygo"

// Only the local recorder can request a microphone, after the person explicitly
// picks the mic track and starts this recording. Windows permission still applies.
func recorderPermission(req mygo.PermissionRequest, micSelected, starting bool) bool {
	return starting && micSelected && req.Origin == "mygo://localhost" &&
		len(req.Permissions) == 1 && req.Permissions[0] == mygo.PermissionMicrophone
}
