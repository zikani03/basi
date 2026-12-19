package basi

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	content := `
Fill "x" "something something here" 
Fill "#x" "something something here"
Fill ".x" "something something here"
Fill "[name=email]" "something something here"
Fill "some element with whitespace" "something something here"
Fill ".input[type=\"text\"]" "something something here"
Click "existent" "something"
Click "GetByRole( \"existent\" )"
Click    "existent"   "this should be accepted" # "not this"
	`

	_, err := Parse("test.yaml", strings.NewReader(content))
	if err != nil {
		t.Fail()
	}
}

func TestParseFail(t *testing.T) {
	cases := []string{
		`Fill "x" "something something here" "extra"`,
		`InvalidAction "#x" "something something here"`,
		`Fill`,
		`Fill "" "something something here" "something else"`,
		`Fill some element with whitespace "something something here"`,
		`Fill .input[type=\"text\"] "something something here"`,
		`Click 'single quote' "something"`,
		`Click GetByRole( \"existent\" )`,
		`Click    "existent"   "this should be accepted" "not this"`,
	}

	for _, content := range cases {
		_, err := Parse("test.yaml", strings.NewReader(content))
		if err == nil {
			t.Errorf("expected case to fail with content: %s", content)
		}
	}
}

func TestParseActionNamePrefixes(t *testing.T) {
	// The lexer picks the first matching alternation, so action names sharing
	// a prefix must not shadow each other regardless of slice order.
	cases := []string{
		`Always "invariant"`,
		`As "alice"`,
		`Await "invited"`,
		`Await "invited" 30`,
		`Signal "sent"`,
		`Signal "invited" $link`,
		`Capture "#invite-link" "href" $link`,
		`Capture "#invite-link" $link`,
		`Barrier "ready"`,
		`SelectOption "sel" "value"`,
		`UploadFile "input" "file.txt"`,
	}

	for _, content := range cases {
		_, err := Parse("test.basi", strings.NewReader(content))
		if err != nil {
			t.Errorf("expected case to parse, got error for %q: %v", content, err)
		}
	}
}

func TestParseExpectWithoutOperands(t *testing.T) {
	// Expect* actions are allowed without operands: they assert against the
	// locator established by the preceding action.
	parsed, err := Parse("test.basi", strings.NewReader("Click \"#x\"\nExpectVisible\n"))
	if err != nil {
		t.Fatalf("expected bare ExpectVisible to parse: %v", err)
	}
	if len(parsed.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(parsed.Actions))
	}

	// Non-Expect actions still require at least one operand.
	if _, err := Parse("test.basi", strings.NewReader("Fill\n")); err == nil {
		t.Error("expected operand-less Fill to fail")
	}
}

func TestParseActionPositions(t *testing.T) {
	content := "Title : \"t\"\n---\nGoto \"https://example.com\"\nClick \"#x\"\n"
	parsed, err := Parse("test.basi", strings.NewReader(content))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(parsed.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(parsed.Actions))
	}
	if parsed.Actions[0].Pos.Line == 0 || parsed.Actions[1].Pos.Line == 0 {
		t.Errorf("expected non-zero positions, got %v and %v", parsed.Actions[0].Pos, parsed.Actions[1].Pos)
	}
	if parsed.Actions[1].Pos.Line != parsed.Actions[0].Pos.Line+1 {
		t.Errorf("expected consecutive lines, got %d and %d", parsed.Actions[0].Pos.Line, parsed.Actions[1].Pos.Line)
	}
}

func TestParseMetadata(t *testing.T) {
	cases := []string{
		`ID            : "Some random ID"
---
Goto "https://nndi.cloud"
`,
		`ID            : "Some random ID without separator"

Goto "https://nndi.cloud"
`,
		`ID            : "Some random ID"
URL           : "https://nndi.cloud"
Title         : "Navigate to home on nndi"
Headless      : "yes"
Description   : "Navigates to the NNDI website and clicks the Home link"
Browser       : "chromium"
---
Goto "https://nndi.cloud"
Click "#navbar > ul > li.active > a"
ExpectAttr "data-nav-section" "home"
Screenshot "body" "./test-nndi.png"
`,
	}

	for _, content := range cases {
		_, err := Parse("test.yaml", strings.NewReader(content))
		if err != nil {
			t.Errorf("test failed with error: %v on \n\t%s", err, content)
		}
	}
}
