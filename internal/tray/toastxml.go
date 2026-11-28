package tray

import (
	"encoding/xml"
	"fmt"
	"strings"
)

// The Windows toast XML is built in a platform-neutral file so it can be
// tested everywhere.

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// toastXML builds the toast. Persistent toasts use the "reminder" scenario,
// which keeps them on screen until the user clicks one of the buttons.
// Toasts are silent: V-Chat plays its own notification sound.
func toastXML(title, body, conv, icon string, persistent bool) string {
	launch := xmlEscape("open:" + conv)
	var b strings.Builder
	scenario := ""
	if persistent {
		scenario = ` scenario="reminder"`
	}
	fmt.Fprintf(&b, `<toast activationType="foreground" launch="%s"%s>`, launch, scenario)
	b.WriteString(`<visual><binding template="ToastGeneric">`)
	if icon != "" {
		fmt.Fprintf(&b, `<image placement="appLogoOverride" src="%s"/>`, xmlEscape(icon))
	}
	fmt.Fprintf(&b, `<text>%s</text><text>%s</text>`, xmlEscape(title), xmlEscape(body))
	b.WriteString(`</binding></visual><audio silent="true"/>`)
	if persistent {
		fmt.Fprintf(&b, `<actions><action content="Open chat" activationType="foreground" arguments="%s"/>`+
			`<action content="Dismiss" activationType="system" arguments="dismiss"/></actions>`, launch)
	}
	b.WriteString(`</toast>`)
	return b.String()
}
