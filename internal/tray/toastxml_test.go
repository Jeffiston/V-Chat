package tray

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestToastXML(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		x := toastXML(`Bob <& "Co"`, "a < b && c > d", "dm:0123456789abcdef0123456789abcdef", `C:\V-Chat\icon.png`, persistent)
		var v struct {
			Launch   string   `xml:"launch,attr"`
			Scenario string   `xml:"scenario,attr"`
			Texts    []string `xml:"visual>binding>text"`
			Actions  []struct {
				Content   string `xml:"content,attr"`
				Arguments string `xml:"arguments,attr"`
				Type      string `xml:"activationType,attr"`
			} `xml:"actions>action"`
			Audio struct {
				Silent string `xml:"silent,attr"`
			} `xml:"audio"`
		}
		if err := xml.Unmarshal([]byte(x), &v); err != nil {
			t.Fatalf("invalid XML: %v\n%s", err, x)
		}
		if v.Launch != "open:dm:0123456789abcdef0123456789abcdef" || v.Texts[0] != `Bob <& "Co"` || v.Texts[1] != "a < b && c > d" {
			t.Fatalf("decoded = %+v", v)
		}
		if v.Audio.Silent != "true" {
			t.Error("toast is not silent")
		}
		if persistent {
			if v.Scenario != "reminder" || len(v.Actions) != 2 || v.Actions[0].Arguments != v.Launch || v.Actions[1].Type != "system" {
				t.Fatalf("persistent toast = %+v", v)
			}
		} else if v.Scenario != "" || len(v.Actions) != 0 || strings.Contains(x, "reminder") {
			t.Fatalf("normal toast = %+v", v)
		}
	}
}
