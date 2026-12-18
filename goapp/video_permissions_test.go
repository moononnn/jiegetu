package main

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestRecorderPermissionRequiresLocalActiveMicrophoneChoice(t *testing.T) {
	own := mygo.PermissionRequest{Origin: "mygo://localhost", Permissions: []mygo.Permission{mygo.PermissionMicrophone}}
	if !recorderPermission(own, true, true) {
		t.Fatal("explicit local microphone choice was rejected")
	}
	if recorderPermission(own, false, true) || recorderPermission(own, true, false) {
		t.Fatal("request without microphone selection or active start was granted")
	}
	own.Permissions = append(own.Permissions, mygo.PermissionCamera)
	if recorderPermission(own, true, true) {
		t.Fatal("camera cannot be enabled through a recorder microphone request")
	}
	own.Permissions = own.Permissions[:1]
	own.Origin = "https://example.invalid"
	if recorderPermission(own, true, true) {
		t.Fatal("remote origins must not get recorder permission")
	}
}
