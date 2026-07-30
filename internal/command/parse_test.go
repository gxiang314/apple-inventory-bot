package command

import (
	"strings"
	"testing"
)

func TestParseRecognisesEveryCommand(t *testing.T) {
	tests := []struct {
		name string
		text string
		want Cmd
	}{
		{
			name: "list",
			text: "/watch list",
			want: Cmd{Kind: KindList},
		},
		{
			name: "remove names its target",
			text: "/watch rm air",
			want: Cmd{Kind: KindRemove, Name: "air"},
		},
		{
			name: "seed without force",
			text: "/watch seed",
			want: Cmd{Kind: KindSeed},
		},
		{
			name: "seed with force",
			text: "/watch seed --force",
			want: Cmd{Kind: KindSeed, Force: true},
		},
		{
			name: "clear",
			text: "/watch clear",
			want: Cmd{Kind: KindClear},
		},
		{
			name: "status",
			text: "/status",
			want: Cmd{Kind: KindStatus},
		},
		{
			name: "help",
			text: "/help",
			want: Cmd{Kind: KindHelp},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a chat message holding one command
			// When it is parsed
			got, err := Parse(tc.text)
			// Then the command is recognised with its arguments
			if err != nil {
				t.Fatalf("Parse(%q) returned error %v, want success", tc.text, err)
			}
			if got.Kind != tc.want.Kind {
				t.Errorf("Kind = %v, want %v", got.Kind, tc.want.Kind)
			}
			if got.Name != tc.want.Name {
				t.Errorf("Name = %q, want %q", got.Name, tc.want.Name)
			}
			if got.Force != tc.want.Force {
				t.Errorf("Force = %v, want %v", got.Force, tc.want.Force)
			}
		})
	}
}

func TestParseStripsBotMention(t *testing.T) {
	// Telegram appends @botname to commands sent in a group chat.
	tests := []struct {
		name string
		text string
		want Kind
	}{
		{name: "mention on watch", text: "/watch@my_bot list", want: KindList},
		{name: "mention on status", text: "/status@my_bot", want: KindStatus},
		{name: "mention on help", text: "/help@my_bot", want: KindHelp},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a command carrying the bot mention Telegram adds in groups
			// When it is parsed
			got, err := Parse(tc.text)
			// Then the mention is ignored and the command still resolves
			if err != nil {
				t.Fatalf("Parse(%q) returned error %v, want success", tc.text, err)
			}
			if got.Kind != tc.want {
				t.Errorf("Kind = %v, want %v", got.Kind, tc.want)
			}
		})
	}
}

func TestParseAddCollectsFields(t *testing.T) {
	// Given an add command carrying every supported field
	text := "/watch add name=air model=macbookair screen=13 mem=8gb,16gb disk=256gb keywords=M2,Refurb expect=20000 under=10 over=5"
	// When it is parsed
	got, err := Parse(text)
	// Then every field is captured on the command
	if err != nil {
		t.Fatalf("Parse returned error %v, want success", err)
	}
	if got.Kind != KindAdd {
		t.Fatalf("Kind = %v, want KindAdd", got.Kind)
	}
	if got.Rule.Name != "air" {
		t.Errorf("Name = %q, want %q", got.Rule.Name, "air")
	}
	if got.Rule.Model != "macbookair" {
		t.Errorf("Model = %q, want %q", got.Rule.Model, "macbookair")
	}
	if got.Rule.Screen != "13" {
		t.Errorf("Screen = %q, want %q", got.Rule.Screen, "13")
	}
	if strings.Join(got.Rule.Mem, ",") != "8gb,16gb" {
		t.Errorf("Mem = %v, want [8gb 16gb]", got.Rule.Mem)
	}
	if strings.Join(got.Rule.Disk, ",") != "256gb" {
		t.Errorf("Disk = %v, want [256gb]", got.Rule.Disk)
	}
	if strings.Join(got.Rule.Keywords, ",") != "M2,Refurb" {
		t.Errorf("Keywords = %v, want [M2 Refurb]", got.Rule.Keywords)
	}
	if got.Rule.Expect != 20000 {
		t.Errorf("Expect = %v, want 20000", got.Rule.Expect)
	}
	if got.Rule.Under != 10 {
		t.Errorf("Under = %v, want 10", got.Rule.Under)
	}
	if got.Rule.Over != 5 {
		t.Errorf("Over = %v, want 5", got.Rule.Over)
	}
}

func TestParseSetCollectsOnlyNamedFields(t *testing.T) {
	// Given a set command naming a rule and two fields
	text := "/watch set air expect=18000 mem=16gb"
	// When it is parsed
	got, err := Parse(text)
	// Then the target and exactly those fields are recorded
	if err != nil {
		t.Fatalf("Parse returned error %v, want success", err)
	}
	if got.Kind != KindSet {
		t.Fatalf("Kind = %v, want KindSet", got.Kind)
	}
	if got.Name != "air" {
		t.Errorf("Name = %q, want %q", got.Name, "air")
	}
	wantFields := map[string]bool{"expect": true, "mem": true}
	if len(got.Fields) != len(wantFields) {
		t.Fatalf("Fields = %v, want %d entries", got.Fields, len(wantFields))
	}
	for f := range wantFields {
		if _, ok := got.Fields[f]; !ok {
			t.Errorf("Fields is missing %q, got %v", f, got.Fields)
		}
	}
}

func TestParseSplitsKeyValueOnFirstEqualsOnly(t *testing.T) {
	// Given a value that itself contains an equals sign
	text := "/watch add name=air keywords=a=b"
	// When it is parsed
	got, err := Parse(text)
	// Then only the first equals separates key from value
	if err != nil {
		t.Fatalf("Parse returned error %v, want success", err)
	}
	if len(got.Rule.Keywords) != 1 || got.Rule.Keywords[0] != "a=b" {
		t.Errorf("Keywords = %v, want [a=b]", got.Rule.Keywords)
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		wantWord string // the error must name what was wrong
	}{
		{name: "unknown top-level command", text: "/deploy now", wantWord: "deploy"},
		{name: "unknown watch subcommand", text: "/watch frobnicate", wantWord: "frobnicate"},
		{name: "unknown field on add", text: "/watch add name=air colour=red", wantWord: "colour"},
		{name: "unknown field on set", text: "/watch set air colour=red", wantWord: "colour"},
		{name: "add without a name", text: "/watch add model=macbookair", wantWord: "name"},
		{name: "remove without a target", text: "/watch rm", wantWord: "name"},
		{name: "set without a target", text: "/watch set", wantWord: "name"},
		{name: "set without any field", text: "/watch set air", wantWord: "field"},
		{name: "bare word without a slash", text: "watch list", wantWord: "command"},
		{name: "empty message", text: "   ", wantWord: "command"},
		{name: "add field missing equals", text: "/watch add name=air model", wantWord: "model"},
		{name: "unknown seed flag", text: "/watch seed --now", wantWord: "--now"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a malformed or unknown command
			// When it is parsed
			_, err := Parse(tc.text)
			// Then it is rejected with an error naming the offending input
			if err == nil {
				t.Fatalf("Parse(%q) succeeded, want an error", tc.text)
			}
			if !strings.Contains(err.Error(), tc.wantWord) {
				t.Errorf("error %q does not mention %q", err.Error(), tc.wantWord)
			}
		})
	}
}
