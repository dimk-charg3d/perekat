package doctor

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

// adbEnv is the variable that points at an adb binary.
const adbEnv = "PEREKAT_ADB"

// androidPackage is the Android application of Perekat.
const androidPackage = "io.github.charg3d.perekat"

// androidDevice is one line of `adb devices -l`.
type androidDevice struct {
	Serial string
	State  string
}

// adbPath finds adb the way the adb package does, through the injectable
// environment: PEREKAT_ADB, PATH, then an Android SDK in the usual places.
func adbPath(env *Env) (string, error) {
	if p := env.getenv(adbEnv); p != "" {
		return p, nil
	}
	if p, err := env.lookPath("adb"); err == nil && p != "" {
		return p, nil
	}
	var candidates []string
	for _, key := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if dir := env.getenv(key); dir != "" {
			candidates = append(candidates, filepath.Join(dir, "platform-tools", "adb"))
		}
	}
	if env.HomeDir != "" {
		candidates = append(candidates, filepath.Join(env.HomeDir, "Android", "Sdk", "platform-tools", "adb"))
	}
	for _, candidate := range candidates {
		if _, err := env.stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", errors.New("the adb program was not found")
}

// parseDevices reads `adb devices -l`.
func parseDevices(out []byte) []androidDevice {
	var devices []androidDevice
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		devices = append(devices, androidDevice{Serial: fields[0], State: fields[1]})
	}
	return devices
}

// checkADB verifies that adb exists, starts and sees a device.
func checkADB(ctx context.Context, env *Env) result {
	res := newResult("adb")
	path, err := adbPath(env)
	if err != nil {
		return res.finish(StatusFail, "adb is not installed or not on PATH").
			withFix("sudo apt install android-tools-adb  # or set PEREKAT_ADB to the platform-tools adb")
	}
	res.detail("path", path)

	out, err := env.run(ctx, path, "devices", "-l")
	if err != nil {
		res.repair = func(ctx context.Context, env *Env) error {
			_, err := env.run(ctx, path, "start-server")
			return err
		}
		res.detail("error", err.Error())
		return res.finish(StatusFail, "adb cannot list devices").
			withFix("adb start-server")
	}

	devices := parseDevices(out)
	res.detail("devices", len(devices))
	if len(devices) == 0 {
		return res.finish(StatusWarn, "adb works but no Android device is connected").
			withFix("connect a device over USB, or `adb connect <host:port>`")
	}

	var unauthorized, offline int
	for _, d := range devices {
		switch d.State {
		case "unauthorized":
			unauthorized++
		case "offline":
			offline++
		}
	}
	switch {
	case unauthorized > 0:
		res.detail("unauthorized", unauthorized)
		return res.finish(StatusWarn, "%d device(s) wait for the RSA key to be accepted", unauthorized).
			withFix("adb kill-server && adb devices  # then accept the key on the device")
	case offline > 0:
		res.detail("offline", offline)
		return res.finish(StatusWarn, "%d device(s) are offline", offline).
			withFix("adb reconnect offline")
	default:
		return res.finish(StatusOK, "%d device(s) ready", len(devices))
	}
}

// checkAndroidPermissions verifies the permissions the Android application
// needs on each connected device: the app installed, accessibility enabled
// and screen capture allowed.
func checkAndroidPermissions(ctx context.Context, env *Env) result {
	res := newResult("android-permissions")
	path, err := adbPath(env)
	if err != nil {
		return res.finish(StatusSkipped, "adb is not available, so Android permissions cannot be checked")
	}
	out, err := env.run(ctx, path, "devices")
	if err != nil {
		return res.finish(StatusSkipped, "adb cannot list devices: %v", err)
	}
	devices := parseDevices(out)
	if len(devices) == 0 {
		return res.finish(StatusSkipped, "no Android device is connected")
	}

	problems := 0
	unauthorized := 0
	for _, d := range devices {
		entry := map[string]string{"state": d.State}
		res.detail(d.Serial, entry)
		if d.State != "device" {
			entry["problem"] = "device is " + d.State
			problems++
			if d.State == "unauthorized" {
				unauthorized++
			}
			continue
		}
		if out, err := env.run(ctx, path, "-s", d.Serial, "shell", "pm", "list", "packages", androidPackage); err != nil || !strings.Contains(string(out), androidPackage) {
			entry["installed"] = "no"
			problems++
		} else {
			entry["installed"] = "yes"
		}
		if out, err := env.run(ctx, path, "-s", d.Serial, "shell", "settings", "get", "secure", "enabled_accessibility_services"); err != nil || !strings.Contains(string(out), androidPackage) {
			entry["accessibility"] = "off"
			problems++
		} else {
			entry["accessibility"] = "on"
		}
		out, err := env.run(ctx, path, "-s", d.Serial, "shell", "appops", "get", androidPackage, "PROJECT_MEDIA")
		switch {
		case err != nil:
			entry["screenCapture"] = "unknown"
		case strings.Contains(string(out), "allow"):
			entry["screenCapture"] = "allowed"
		default:
			entry["screenCapture"] = "not allowed"
			problems++
		}
	}

	switch {
	case unauthorized > 0:
		return res.finish(StatusFail, "%d device(s) are unauthorized; accept the key and enable the app permissions", unauthorized).
			withFix("adb devices  # accept the RSA key, then open Perekat on the device")
	case problems > 0:
		return res.finish(StatusWarn, "%d permission problem(s) on the connected device(s)", problems).
			withFix("open Perekat on the device and enable accessibility and screen capture")
	default:
		return res.finish(StatusOK, "the app and its permissions are in place on %d device(s)", len(devices))
	}
}

// withFix sets the suggested command.
func (r result) withFix(command string) result {
	r.Fix = command
	return r
}
