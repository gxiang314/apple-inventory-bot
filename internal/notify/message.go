// Package notify delivers alerts to Telegram.
//
// Rendering lives in internal/chat, where it is pluggable per platform: Telegram
// takes HTML, Line takes plain text only. This package only sends. A second
// platform therefore needs a Sender here and a Renderer there, paired by
// whichever caller wires them together — they must agree, and nothing but the
// wiring knows which pair is correct.
package notify
