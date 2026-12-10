package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/desktop"
)

func TestSettingsDefaults(t *testing.T) {
	c := newTestCore(t)
	s := c.Settings()
	if s.Name != "test-device" {
		t.Fatalf("name = %q", s.Name)
	}
	if !s.Clipboard || !s.FileAccess || !s.Mirror {
		t.Fatalf("defaults should share the clipboard, files and downloads: %+v", s)
	}
	if s.Language != "ru" {
		t.Fatalf("language = %q", s.Language)
	}
	if s.Transport != "direct" {
		t.Fatalf("transport = %q", s.Transport)
	}
	if s.DownloadDir == "" {
		t.Fatal("download folder is empty")
	}
	if s.Colors == nil || len(s.Colors) != 0 {
		t.Fatalf("colors = %v", s.Colors)
	}
}

func TestSaveSettingsValidation(t *testing.T) {
	c := newTestCore(t)
	valid := func() Settings {
		return Settings{
			Name:        "test-device",
			DownloadDir: t.TempDir(),
			Language:    "ru",
			Autostart:   desktop.Autostart(),
		}
	}
	file := filepath.Join(t.TempDir(), "not-a-folder")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Settings){
		"empty name":     func(s *Settings) { s.Name = "   " },
		"long name":      func(s *Settings) { s.Name = strings.Repeat("a", 65) },
		"multiline name": func(s *Settings) { s.Name = "a\nb" },
		"missing folder": func(s *Settings) { s.DownloadDir = filepath.Join(t.TempDir(), "missing") },
		"file as folder": func(s *Settings) { s.DownloadDir = file },
		"bad language":   func(s *Settings) { s.Language = "de" },
		"bad color":      func(s *Settings) { s.Colors = map[string]string{"dev": "red"} },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			s := valid()
			change(&s)
			if err := c.SaveSettings(s); err == nil {
				t.Fatal("SaveSettings accepted an invalid setting")
			}
		})
	}
}

func TestSaveSettingsRoundtrip(t *testing.T) {
	c := newTestCore(t)
	download := t.TempDir()
	c.settingsMu.Lock()
	c.stored.Shares = []Share{{Name: "Docs", Path: "/tmp/docs"}}
	c.stored.Sync = map[string]peerSync{"peer": {ClipboardOff: true}}
	c.settingsMu.Unlock()

	want := Settings{
		Name:        "test-device",
		DownloadDir: download,
		Clipboard:   false,
		Language:    "en",
		KDEConnect:  false,
		FileAccess:  false,
		Autostart:   desktop.Autostart(),
		Mirror:      false,
		Transport:   "direct",
		Colors:      map[string]string{testDeviceID: "#1a2b3c"},
	}
	if err := c.SaveSettings(want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.settingsPath()); err != nil {
		t.Fatal(err)
	}

	got := c.Settings()
	if got.Name != want.Name || got.DownloadDir != download || got.Language != "en" {
		t.Fatalf("settings = %+v", got)
	}
	if got.Clipboard || got.FileAccess || got.Mirror {
		t.Fatalf("switches were not saved: %+v", got)
	}
	if got.Colors[testDeviceID] != "#1a2b3c" {
		t.Fatalf("colors = %v", got.Colors)
	}

	c.settingsMu.Lock()
	shares, sync := c.stored.Shares, c.stored.Sync
	c.settingsMu.Unlock()
	if len(shares) != 1 || shares[0].Name != "Docs" {
		t.Fatalf("shares were not preserved: %+v", shares)
	}
	if !sync["peer"].ClipboardOff {
		t.Fatalf("per-device sync was not preserved: %+v", sync)
	}

	// A second Core on the same folder reads what was saved.
	reloaded, err := New(c.log, c.links, c.trust, c.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	if got := reloaded.Settings(); got.Language != "en" || got.DownloadDir != download {
		t.Fatalf("reloaded settings = %+v", got)
	}
}

func TestCommands(t *testing.T) {
	c := newTestCore(t)
	if len(c.Commands()) != 0 {
		t.Fatal("a fresh device offers no commands")
	}
	if err := c.SaveCommands(map[string]string{"": "ls"}); err == nil {
		t.Fatal("a command without a name should be refused")
	}
	if err := c.SaveCommands(map[string]string{"list": "  "}); err == nil {
		t.Fatal("a command without a command line should be refused")
	}
	if err := c.SaveCommands(map[string]string{" lock ": " loginctl lock-session ", "off": "poweroff"}); err != nil {
		t.Fatal(err)
	}
	commands := c.Commands()
	if commands["lock"] != "loginctl lock-session" || commands["off"] != "poweroff" {
		t.Fatalf("commands = %v", commands)
	}
	if len(commands) != 2 {
		t.Fatalf("commands = %v", commands)
	}
	if c.CommandsPath() != filepath.Join(c.dir, "commands.json") {
		t.Fatalf("commands path = %q", c.CommandsPath())
	}
	if err := os.WriteFile(c.CommandsPath(), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(c.Commands()) != 0 {
		t.Fatal("a broken command file should read as empty")
	}
}

func TestSettingsSwitches(t *testing.T) {
	c := newTestCore(t)
	if !c.clipboardEnabled() || !c.fileAccess() || c.foreignAllowed() {
		t.Fatal("unexpected default switches")
	}
	c.settingsMu.Lock()
	c.stored.ClipboardOff = true
	c.stored.FileAccessOff = true
	c.stored.KDEConnectOn = true
	c.stored.DownloadDir = t.TempDir()
	dir := c.stored.DownloadDir
	c.settingsMu.Unlock()

	if c.clipboardEnabled() || c.fileAccess() || !c.foreignAllowed() {
		t.Fatal("stored switches were not applied")
	}
	if got := c.downloadDir(); got != dir {
		t.Fatalf("download folder = %q", got)
	}
}

func TestMainAndTransport(t *testing.T) {
	c := newTestCore(t)
	if c.mainID() != "" || c.isMain("") || c.isMain(testDeviceID) {
		t.Fatal("a fresh device has no main device")
	}
	c.settingsMu.Lock()
	c.stored.Main = testDeviceID
	c.stored.Via = "relay"
	c.settingsMu.Unlock()

	if !c.isMain(testDeviceID) {
		t.Fatal("this device should be the main one")
	}
	if got := c.mainForUI(); got != SelfDevice {
		t.Fatalf("main for UI = %q", got)
	}
	if !c.preferRelay() {
		t.Fatal("the relay should be preferred")
	}
	s := c.Settings()
	if s.Main != SelfDevice || s.Transport != "relay" {
		t.Fatalf("settings = main %q, transport %q", s.Main, s.Transport)
	}

	c.settingsMu.Lock()
	c.stored.Main = "another-device"
	c.settingsMu.Unlock()
	if got := c.Settings().Main; got != "another-device" {
		t.Fatalf("main for UI = %q", got)
	}
}

func TestSetTransport(t *testing.T) {
	c := newTestCore(t)
	if !c.setTransport("relay", 10) {
		t.Fatal("a new choice should be adopted")
	}
	if c.setTransport("relay", 5) {
		t.Fatal("an older choice should be ignored")
	}
	if c.setTransport("bogus", 20) {
		t.Fatal("an unknown way should be ignored")
	}
	if !c.setTransport("", 20) {
		t.Fatal("going back to direct links should be adopted")
	}
	if c.preferRelay() {
		t.Fatal("direct links should be preferred again")
	}
}

func TestSetMain(t *testing.T) {
	c := newTestCore(t)
	if !c.setMain(mainPacket{ID: "a", Time: 10}) {
		t.Fatal("a new choice should be adopted")
	}
	if c.setMain(mainPacket{ID: "b", Time: 5}) {
		t.Fatal("an older choice should be ignored")
	}
	if !c.setMain(mainPacket{ID: "b", Time: 11}) {
		t.Fatal("a newer choice should be adopted")
	}
	if got := c.mainID(); got != "b" {
		t.Fatalf("main = %q", got)
	}
}
