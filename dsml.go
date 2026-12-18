package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const dsmlStart = "<｜DSML｜ calls>"
const dsmlEnd = "</｜DSML｜ calls>"

type toolPolicy struct {
	recovered []invocation
	chat      bool
	single    bool
	schemas   map[string]json.RawMessage
	history   []string
}

type invocation struct {
	id, name string
	input    object
}

// Consult only the tools and restrictions advertised on this HTTP request.
func requestTools(raw []byte, chat bool) *toolPolicy {
	var r struct {
		Model string
		N     int
		Tools []struct {
			Name, Type string
			Schema     json.RawMessage `json:"input_schema"`
			Deferred   bool            `json:"defer_loading"`
			Function   struct {
				Name       string
				Parameters json.RawMessage
			}
		}
		Choice   json.RawMessage `json:"tool_choice"`
		Parallel *bool           `json:"parallel_tool_calls"`
	}
	if json.Unmarshal(raw, &r) != nil || !strings.EqualFold(r.Model, "warlock") || len(r.Tools) == 0 || r.N > 1 {
		return nil
	}
	p := &toolPolicy{chat: chat, schemas: make(map[string]json.RawMessage), single: r.Parallel != nil && !*r.Parallel}
	var choice struct {
		Type, Name string
		Function   struct{ Name string }
		Single     bool `json:"disable_parallel_tool_use"`
	}
	only := ""
	switch string(r.Choice) {
	case "", "null", `"auto"`, `"required"`:
	default:
		if json.Unmarshal(r.Choice, &choice) != nil {
			return nil
		}
		p.single = p.single || choice.Single
		switch {
		case !chat && (choice.Type == "auto" || choice.Type == "any"):
		case !chat && choice.Type == "tool" && choice.Name != "":
			only = choice.Name
		case chat && choice.Type == "function" && choice.Function.Name != "":
			only = choice.Function.Name
		default:
			return nil
		}
	}
	for _, t := range r.Tools {
		name, schema := t.Name, t.Schema
		if chat {
			if t.Type != "function" {
				continue
			}
			name, schema = t.Function.Name, t.Function.Parameters
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","maxProperties":0}`)
			}
		} else if t.Deferred || (t.Type != "" && t.Type != "custom") {
			continue
		}
		if name == "" || len(schema) == 0 || (only != "" && name != only) {
			continue
		}
		if _, duplicate := p.schemas[name]; duplicate {
			return nil
		}
		p.schemas[name] = schema
	}
	if len(p.schemas) == 0 {
		return nil
	}
	// A pasted example or an echoed tool result must not become a fresh invocation.
	if bytes.Contains(raw, []byte("DSML")) {
		d := json.NewDecoder(bytes.NewReader(raw))
		for {
			token, err := d.Token()
			if err != nil {
				break
			}
			if s, ok := token.(string); ok && strings.Contains(s, dsmlStart) {
				p.history = append(p.history, s)
			}
		}
	}
	return p
}

func (p *toolPolicy) allows(name string, input object) bool {
	raw, ok := p.schemas[name]
	if !ok {
		return false
	}
	s, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil || s == nil {
		return false
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	const loc = "urn:warlock:tool"
	if compiler.AddResource(loc, s) != nil {
		return false
	}
	schema, err := compiler.Compile(loc)
	return err == nil && schema.Validate(input) == nil
}

// DSML strings are verbatim, including shell redirections, heredocs and ampersands.
type markup string

func (s *markup) take(tag string) bool {
	rest, ok := strings.CutPrefix(strings.TrimLeft(string(*s), " \t\r\n"), tag)
	if ok {
		*s = markup(rest)
	}
	return ok
}

func (s *markup) until(tag string) (string, bool) {
	v, rest, ok := strings.Cut(string(*s), tag)
	if ok {
		*s = markup(rest)
	}
	return v, ok && !strings.Contains(v, "｜DSML｜")
}

func (s *markup) inputs() object {
	args := object{}
	for s.take(`<｜DSML｜ parameter name="`) {
		key, ok := s.until(`" string="`)
		if !ok || key == "" || strings.ContainsAny(key, "\"<>\r\n") {
			return nil
		}
		if _, dup := args[key]; dup {
			return nil
		}
		kind, ok := s.until(`">`)
		if !ok {
			return nil
		}
		val, ok := s.until("</｜DSML｜ parameter>")
		if !ok {
			return nil
		}
		switch kind {
		case "true":
			args[key] = val
		case "false":
			n, err := jsonschema.UnmarshalJSON(strings.NewReader(val))
			if _, str := n.(string); err != nil || str {
				return nil
			}
			args[key] = n
		default:
			return nil
		}
	}
	return args
}

func (p *toolPolicy) recover(body string) (string, []invocation) {
	before, _, ok := strings.Cut(body, dsmlStart)
	if !ok || (before != "" && !strings.HasSuffix(before, "\n")) ||
		strings.Count(before, "```")%2 != 0 || strings.Count(before, "~~~")%2 != 0 ||
		strings.Contains(before, "｜DSML｜") {
		return body, nil
	}
	tail := strings.TrimRight(body[len(before):], " \n\t\r")
	if !strings.HasSuffix(tail, dsmlEnd) {
		return body, nil
	}
	for _, v := range p.history {
		if strings.Contains(v, tail) {
			return body, nil
		}
	}
	s := markup(tail[len(dsmlStart):])
	var calls []invocation
	seen := map[string]bool{}
	for s.take(`<｜DSML｜ invoke name="`) {
		name, ok := s.until(`">`)
		if !ok || strings.ContainsAny(name, "\"<>\r\n") || (p.single && len(calls) > 0) {
			return body, nil
		}
		input := s.inputs()
		if input == nil || !s.take("</｜DSML｜ invoke>") || !p.allows(name, input) {
			return body, nil
		}
		key := name + "\x00" + string(asJSON(input))
		if seen[key] {
			return body, nil
		}
		seen[key] = true
		var token [12]byte
		if _, err := rand.Read(token[:]); err != nil {
			return body, nil
		}
		prefix := "toolu_"
		if p.chat {
			prefix = "call_"
		}
		calls = append(calls, invocation{prefix + hex.EncodeToString(token[:]), name, input})
	}
	if len(calls) == 0 || !s.take(dsmlEnd) || s != "" {
		return body, nil
	}
	p.recovered = calls
	return before, calls
}

func asJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return data
}

func (c invocation) tool() object {
	return object{"type": "tool_use", "id": c.id, "name": c.name, "input": c.input}
}

func functions(calls []invocation, stream bool) []object {
	var tools []object
	for i, c := range calls {
		t := object{"type": "function", "id": c.id, "function": object{"name": c.name, "arguments": string(asJSON(c.input))}}
		if stream {
			t["index"] = i
		}
		tools = append(tools, t)
	}
	return tools
}
