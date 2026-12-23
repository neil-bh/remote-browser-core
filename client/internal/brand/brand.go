// Package brand holds the app icon and the emblem used in the About dialog and the status bar mark.
package brand

import _ "embed"

// Icon256 is RBV Control's own app icon (window, taskbar, Alt+Tab and the exe), 256x256. It is not the publisher's
// emblem, which belongs in the About dialog and the status bar.
//
//go:embed rbv-icon-256.png
var Icon256 []byte

// Emblem512 is the full emblem for the About dialog, 512x512.
//
//go:embed emblem-512.png
var Emblem512 []byte

// Icon64 is the base of the tray icon, 64x64: the app icon without its small details, the eye kept clear of the
// status dot drawn in the bottom-right corner.
//
//go:embed rbv-icon-64.png
var Icon64 []byte
