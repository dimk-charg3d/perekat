package main

import (
	"strings"
	"testing"
)

// These are the messages a person sees for a common mistake. The test pins
// the helpful part, not the whole wording.

func TestScreenErrorForNegativeWidth(t *testing.T) {
	_, err := parseScreenArgs([]string{"phone", "--width", "-1"})
	if err == nil || !strings.Contains(err.Error(), "--width must be 0 or more") {
		t.Fatalf("error = %v", err)
	}
}

func TestGestureErrorNamesTheChoices(t *testing.T) {
	_, err := parseGestureArgs([]string{"phone", "nope"})
	if err == nil || !strings.Contains(err.Error(), "want tap, swipe, back, text or ui_tree") {
		t.Fatalf("error = %v", err)
	}
}

func TestRecordStepsEmptyExplainsHowToRecord(t *testing.T) {
	_, err := readRecordSteps(strings.NewReader(""))
	if err == nil || !strings.Contains(err.Error(), `type steps like "tap 10 20"`) {
		t.Fatalf("error = %v", err)
	}
}

func TestGestureCoordinateErrorNamesTheValue(t *testing.T) {
	_, err := parseGestureArgs([]string{"phone", "tap", "x", "2"})
	if err == nil || !strings.Contains(err.Error(), `tap x "x" is not a number`) {
		t.Fatalf("error = %v", err)
	}
}
