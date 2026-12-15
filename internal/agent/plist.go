package agent

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/template"
	"time"
)

// Spec describes the launchd job.
type Spec struct {
	Label   string
	Program string        // absolute path of the kauri binary
	Args    []string      // arguments after Program
	Every   time.Duration // StartInterval
	Env     map[string]string
	LogFile string // stdout and stderr of the job
}

var plistTemplate = template.Must(template.New("plist").Funcs(template.FuncMap{
	"x": func(s string) (string, error) {
		var b strings.Builder
		err := xml.EscapeText(&b, []byte(s))
		return b.String(), err
	},
	"seconds": func(d time.Duration) int64 { return int64(d / time.Second) },
}).Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>{{x .Label}}</string>
	<key>ProgramArguments</key>
	<array>
		<string>{{x .Program}}</string>
{{- range .Args}}
		<string>{{x .}}</string>
{{- end}}
	</array>
	<key>StartInterval</key>
	<integer>{{seconds .Every}}</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>LowPriorityIO</key>
	<true/>
	<key>EnvironmentVariables</key>
	<dict>
{{- range $k, $v := .Env}}
		<key>{{x $k}}</key>
		<string>{{x $v}}</string>
{{- end}}
	</dict>
	<key>StandardOutPath</key>
	<string>{{x .LogFile}}</string>
	<key>StandardErrorPath</key>
	<string>{{x .LogFile}}</string>
</dict>
</plist>
`))

// Plist renders the job's property list.
func Plist(s Spec) ([]byte, error) {
	if s.Label == "" || s.Program == "" || s.Every < time.Second || s.LogFile == "" {
		return nil, errors.New("incomplete launchd job spec")
	}
	var buf bytes.Buffer
	if err := plistTemplate.Execute(&buf, s); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Installed is what an installed plist says, read back for `agent status`.
type Installed struct {
	Program string
	Args    []string
	Every   time.Duration
	Env     map[string]string
}

// ParsePlist reads the fields Kauri cares about from an XML property list.
func ParsePlist(data []byte) (Installed, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	var root any
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Installed{}, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "dict" {
			if root, err = decodeValue(dec, se); err != nil {
				return Installed{}, err
			}
			break
		}
	}
	dict, ok := root.(map[string]any)
	if !ok {
		return Installed{}, errors.New("property list has no top-level dict")
	}

	var inst Installed
	if args, ok := dict["ProgramArguments"].([]any); ok {
		for i, a := range args {
			s, _ := a.(string)
			if i == 0 {
				inst.Program = s
			} else {
				inst.Args = append(inst.Args, s)
			}
		}
	}
	if n, ok := dict["StartInterval"].(int64); ok {
		inst.Every = time.Duration(n) * time.Second
	}
	if env, ok := dict["EnvironmentVariables"].(map[string]any); ok {
		inst.Env = map[string]string{}
		for k, v := range env {
			if s, ok := v.(string); ok {
				inst.Env[k] = s
			}
		}
	}
	return inst, nil
}

// decodeValue decodes the plist value whose start element is se: dict, array,
// string, integer, true or false. Other types decode as their text.
func decodeValue(dec *xml.Decoder, se xml.StartElement) (any, error) {
	switch se.Name.Local {
	case "dict":
		m := map[string]any{}
		var key string
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "key" {
					var k string
					if err := dec.DecodeElement(&k, &t); err != nil {
						return nil, err
					}
					key = k
					continue
				}
				v, err := decodeValue(dec, t)
				if err != nil {
					return nil, err
				}
				m[key] = v
			case xml.EndElement:
				return m, nil
			}
		}
	case "array":
		var arr []any
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.StartElement:
				v, err := decodeValue(dec, t)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			case xml.EndElement:
				return arr, nil
			}
		}
	case "true", "false":
		if err := dec.Skip(); err != nil {
			return nil, err
		}
		return se.Name.Local == "true", nil
	case "integer":
		var s string
		if err := dec.DecodeElement(&s, &se); err != nil {
			return nil, err
		}
		n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("bad integer %q in property list", s)
		}
		return n, nil
	default:
		var s string
		if err := dec.DecodeElement(&s, &se); err != nil {
			return nil, err
		}
		return s, nil
	}
}
