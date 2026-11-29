// Package winfocus brings an already open V-Chat chat window to the
// foreground, so clicking the tray icon does not open a second window.
//
// The web UI ends its page title with Marker, an invisible character, so
// the window can be told apart from other windows that happen to be called
// "V-Chat" (a folder in Explorer, an editor with the project open...).
package winfocus

// Marker is appended to the page title by the web UI ("V-Chat" + Marker).
const Marker = "⁠" // WORD JOINER: zero width, invisible

// Title is what an open chat window's title contains.
const Title = "V-Chat" + Marker
