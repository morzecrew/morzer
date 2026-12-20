package launchd

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"maps"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
)

// throttle is how many seconds launchd waits before it starts a crashed
// service again, launchd's own default written down.
const throttle = 10

// exitTimeOut is how long launchd waits after SIGTERM before it sends SIGKILL,
// where a service declares no stop_timeout: launchd's own default.
const exitTimeOut = 20 * time.Second

// startsAtLoad is whether loading a service's plist runs it: RunAtLoad, or a
// KeepAlive, which starts a job at its load whatever RunAtLoad says
// (launchd.plist(5); decision 28).
func startsAtLoad(def nativeplan.Definition) bool {
	return def.AtBoot || def.Restart == "always" || def.Restart == "on-failure"
}

// render is a service's plist (§5.5). It holds no secret value: an `env`
// secret is refused under launchd, since a plist is readable by every local
// user (decision 15).
func render(label, stdout, stderr string, def nativeplan.Definition) ([]byte, error) {
	for _, s := range append(append([]string{def.Program, def.WorkingDir, def.User, def.Group}, def.Args...),
		slices.Concat(slices.Collect(maps.Keys(def.Environment)), slices.Collect(maps.Values(def.Environment)))...) {
		if !plistText(s) {
			return nil, domain.ValidationError(nil,
				"service %q: %q holds a character a launchd plist cannot carry", def.Service, s)
		}
	}

	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	str := func(indent, value string) {
		b.WriteString(indent + "<string>")
		_ = xml.EscapeText(&b, []byte(value)) // a bytes.Buffer does not fail
		b.WriteString("</string>\n")
	}
	key := func(indent, name string) { fmt.Fprintf(&b, "%s<key>%s</key>\n", indent, name) }

	key("\t", "Label")
	str("\t", label)
	key("\t", "ProgramArguments")
	b.WriteString("\t<array>\n")
	for _, arg := range append([]string{def.Program}, def.Args...) {
		str("\t\t", arg)
	}
	b.WriteString("\t</array>\n")
	key("\t", "WorkingDirectory")
	str("\t", def.WorkingDir)
	if len(def.Environment) > 0 {
		key("\t", "EnvironmentVariables")
		b.WriteString("\t<dict>\n")
		for _, k := range slices.Sorted(maps.Keys(def.Environment)) {
			key("\t\t", k)
			str("\t\t", def.Environment[k])
		}
		b.WriteString("\t</dict>\n")
	}
	key("\t", "UserName")
	str("\t", def.User)
	if def.Group != "" {
		key("\t", "GroupName")
		str("\t", def.Group)
	}
	if def.AtBoot {
		key("\t", "RunAtLoad")
		b.WriteString("\t<true/>\n")
	}
	switch def.Restart {
	case "always":
		key("\t", "KeepAlive")
		b.WriteString("\t<true/>\n")
	case "on-failure":
		key("\t", "KeepAlive")
		b.WriteString("\t<dict>\n")
		key("\t\t", "SuccessfulExit")
		b.WriteString("\t\t<false/>\n")
		b.WriteString("\t</dict>\n")
	}
	if def.Restart == "always" || def.Restart == "on-failure" {
		key("\t", "ThrottleInterval")
		fmt.Fprintf(&b, "\t<integer>%d</integer>\n", throttle)
	}
	if def.StopTimeout > 0 {
		key("\t", "ExitTimeOut")
		fmt.Fprintf(&b, "\t<integer>%d</integer>\n", int64((def.StopTimeout+time.Second-1)/time.Second))
	}
	key("\t", "StandardOutPath")
	str("\t", stdout)
	key("\t", "StandardErrorPath")
	str("\t", stderr)
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes(), nil
}

// plistText is whether s is text an XML 1.0 document can carry. EscapeText
// would put U+FFFD in place of any other character, and the service would run
// with a value it was never given.
func plistText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
		case r < 0x20, r >= 0xD800 && r <= 0xDFFF, r == 0xFFFE, r == 0xFFFF:
			return false
		}
	}
	return true
}

// standardOut is the StandardOutPath of the plist data, the dictionary's own
// and not a variable of that name, or "" where it names none, or is not a
// plist.
func standardOut(data []byte) string {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, key := 0, ""
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		switch t := tok.(type) {
		case xml.EndElement:
			depth--
		case xml.StartElement:
			// plist, then dict, then its keys and values.
			if depth++; depth != 3 {
				continue
			}
			depth--
			var text string
			if err := d.DecodeElement(&text, &t); err != nil {
				return ""
			}
			if t.Name.Local == "key" {
				key = text
				continue
			}
			if key == "StandardOutPath" && t.Name.Local == "string" {
				return text
			}
			key = ""
		}
	}
}
