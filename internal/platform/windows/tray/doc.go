//go:build windows

// Package tray implements the Windows tray application UI: Win32 message loop,
// global hotkeys, clipboard/text input delivery, translucent dictation overlay
// and subtitle windows, floating ball, toast notifications, settings windows,
// and tray icons. Platform-neutral configuration types live in
// internal/core/config; registry persistence lives in
// internal/platform/windows/store.
package tray
