package command

import (
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

func TestParseRejectsNonRealNumbers(t *testing.T) {
	// NaN is the dangerous one: every comparison against it is false, so a NaN
	// expect passes every range check and then silences the monitor forever.
	tests := []struct {
		name string
		text string
		want string // the error must name the field the user typed
	}{
		{name: "NaN expect", text: "/watch add name=air expect=NaN", want: "expect"},
		{name: "lowercase nan expect", text: "/watch add name=air expect=nan", want: "expect"},
		{name: "positive infinity under", text: "/watch add name=air expect=1 under=Inf", want: "under"},
		{name: "negative infinity over", text: "/watch add name=air expect=1 over=-Inf", want: "over"},
		{name: "infinity spelled out", text: "/watch add name=air expect=Infinity", want: "expect"},
		{name: "not a number at all", text: "/watch add name=air expect=cheap", want: "expect"},
		{name: "NaN via set", text: "/watch set air expect=NaN", want: "expect"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a numeric field holding NaN, an infinity, or junk
			// When it is parsed
			_, err := Parse(tc.text)
			// Then it is rejected with an error naming that field
			if err == nil {
				t.Fatalf("Parse(%q) succeeded, want an error", tc.text)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name the field %q", err.Error(), tc.want)
			}
		})
	}
}

func TestParseRejectsControlCharacters(t *testing.T) {
	// A newline in a rule name forges extra lines in the alert message, which
	// echoes the rule name, and corrupts the layout of every listing reply.
	tests := []struct {
		name string
		text string
	}{
		{name: "newline in name", text: "/watch add name=ai\nr"},
		{name: "carriage return in name", text: "/watch add name=ai\rr"},
		{name: "tab in model", text: "/watch add name=air model=mac\tbook"},
		{name: "null byte in name", text: "/watch add name=ai\x00r"},
		{name: "escape byte in keywords", text: "/watch add name=air keywords=a\x1bb"},
		{name: "bell in screen", text: "/watch add name=air screen=1\a3"},
		{name: "newline via set", text: "/watch set air model=mac\nbook"},
		{name: "newline in rm target", text: "/watch rm ai\nr"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a field value containing a control character
			// When it is parsed
			_, err := Parse(tc.text)
			// Then it is refused outright rather than escaped
			if err == nil {
				t.Fatalf("Parse(%q) succeeded, want an error", tc.text)
			}
			if !strings.Contains(err.Error(), "control character") {
				t.Errorf("error %q does not mention a control character", err.Error())
			}
		})
	}
}

func TestParseRejectsEmptyAndWhitespaceNames(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{name: "empty name on add", text: "/watch add name="},
		{name: "whitespace-only name on add", text: "/watch add name= "},
		{name: "empty name on set", text: "/watch set   expect=1"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a rule name that is empty or only whitespace
			// When it is parsed
			_, err := Parse(tc.text)
			// Then it is rejected: a nameless rule cannot be referred to again
			if err == nil {
				t.Fatalf("Parse(%q) succeeded, want an error", tc.text)
			}
			if !strings.Contains(err.Error(), "empty") {
				t.Errorf("error %q does not explain that the name is empty", err.Error())
			}
		})
	}
}

func TestParseEnforcesNameLengthCapAtTheBoundary(t *testing.T) {
	tests := []struct {
		name    string
		length  int
		wantErr bool
	}{
		{name: "exactly at the cap is accepted", length: MaxNameLen, wantErr: false},
		{name: "one over the cap is rejected", length: MaxNameLen + 1, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a rule name of exactly the boundary length
			text := "/watch add name=" + strings.Repeat("a", tc.length)
			// When it is parsed
			_, err := Parse(text)
			// Then the cap admits the limit and refuses one beyond it
			if tc.wantErr && err == nil {
				t.Fatalf("name of %d characters was accepted, want rejection", tc.length)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("name of %d characters was rejected (%v), want acceptance", tc.length, err)
			}
		})
	}
}

func TestParseEnforcesValueLengthCapAtTheBoundary(t *testing.T) {
	tests := []struct {
		name    string
		field   string
		length  int
		wantErr bool
	}{
		{name: "model exactly at the cap", field: "model", length: MaxValueLen, wantErr: false},
		{name: "model one over the cap", field: "model", length: MaxValueLen + 1, wantErr: true},
		{name: "screen exactly at the cap", field: "screen", length: MaxValueLen, wantErr: false},
		{name: "screen one over the cap", field: "screen", length: MaxValueLen + 1, wantErr: true},
		{name: "mem element exactly at the cap", field: "mem", length: MaxValueLen, wantErr: false},
		{name: "mem element one over the cap", field: "mem", length: MaxValueLen + 1, wantErr: true},
		{name: "keywords element exactly at the cap", field: "keywords", length: MaxValueLen, wantErr: false},
		{name: "keywords element one over the cap", field: "keywords", length: MaxValueLen + 1, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a filter value of exactly the boundary length
			text := "/watch add name=air " + tc.field + "=" + strings.Repeat("a", tc.length)
			// When it is parsed
			_, err := Parse(text)
			// Then the cap admits the limit and refuses one beyond it
			if tc.wantErr && err == nil {
				t.Fatalf("%s value of %d characters was accepted, want rejection", tc.field, tc.length)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("%s value of %d characters was rejected (%v), want acceptance", tc.field, tc.length, err)
			}
		})
	}
}

func TestParseEnforcesElementCountCapAtTheBoundary(t *testing.T) {
	tests := []struct {
		name    string
		field   string
		count   int
		wantErr bool
	}{
		{name: "mem exactly at the cap", field: "mem", count: MaxElements, wantErr: false},
		{name: "mem one over the cap", field: "mem", count: MaxElements + 1, wantErr: true},
		{name: "disk exactly at the cap", field: "disk", count: MaxElements, wantErr: false},
		{name: "disk one over the cap", field: "disk", count: MaxElements + 1, wantErr: true},
		{name: "keywords exactly at the cap", field: "keywords", count: MaxElements, wantErr: false},
		{name: "keywords one over the cap", field: "keywords", count: MaxElements + 1, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a list field holding exactly the boundary number of elements
			elems := make([]string, tc.count)
			for i := range elems {
				elems[i] = "v" + strings.Repeat("x", i%3)
			}
			// Elements must be distinct enough not to collapse; build unique ones.
			for i := range elems {
				elems[i] = "e" + itoa(i)
			}
			text := "/watch add name=air " + tc.field + "=" + strings.Join(elems, ",")
			// When it is parsed
			_, err := Parse(text)
			// Then the cap admits the limit and refuses one beyond it
			if tc.wantErr && err == nil {
				t.Fatalf("%s with %d elements was accepted, want rejection", tc.field, tc.count)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("%s with %d elements was rejected (%v), want acceptance", tc.field, tc.count, err)
			}
		})
	}
}

func TestSingleValuedFieldsRejectCommas(t *testing.T) {
	t.Run("a comma in model or screen is refused", func(t *testing.T) {
		// Given model and screen are matched exactly, a comma cannot mean "or":
		// it would be stored verbatim as one value no product ever has, leaving
		// a rule that looks deliberate and silently matches nothing forever.
		for _, field := range []string{"model", "screen"} {
			var r config.Rule
			err := applyFields(&r, map[string]string{field: "a,b"})
			if err == nil {
				t.Errorf("%s=a,b was accepted, want a rejection", field)
				continue
			}
			// And the error points at the fields that do take lists, because
			// wanting "either" is a reasonable thing to want
			if !strings.Contains(err.Error(), "cpu") {
				t.Errorf("%s rejection does not mention which fields take lists: %v", field, err)
			}
		}
	})

	t.Run("list fields still accept commas", func(t *testing.T) {
		// Given cpu, mem, disk and keywords are any-of lists
		for _, field := range []string{"cpu", "mem", "disk", "keywords"} {
			var r config.Rule
			if err := applyFields(&r, map[string]string{field: "a,b"}); err != nil {
				t.Errorf("%s=a,b was rejected (%v), want acceptance", field, err)
			}
		}
	})
}

func TestCPUNormalization(t *testing.T) {
	// Given the parser stores "Apple M4 Pro 晶片" as "m4pro", a user typing the
	// chip the way Apple writes it must reach the same value — otherwise the
	// rule validates and never fires.
	var r config.Rule
	if err := applyFields(&r, map[string]string{"cpu": "M4 Pro, M4 Max"}); err != nil {
		t.Fatalf("applyFields: %v", err)
	}
	want := []string{"m4pro", "m4max"}
	if len(r.CPU) != len(want) {
		t.Fatalf("got CPU %v, want %v", r.CPU, want)
	}
	for i, w := range want {
		if r.CPU[i] != w {
			t.Errorf("CPU[%d] = %q, want %q", i, r.CPU[i], w)
		}
	}
}

// itoa keeps the element-count test free of a strconv import in the test file.
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}
