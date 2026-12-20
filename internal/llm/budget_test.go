package llm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestBudgetChargeAndCheck(t *testing.T) {
	b := NewBudget(100)
	if b.Remaining() != 100 {
		t.Errorf("remaining = %d", b.Remaining())
	}
	if err := b.Charge(Usage{TotalTokens: 60}); err != nil {
		t.Fatal(err)
	}
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	if b.Remaining() != 40 {
		t.Errorf("remaining = %d", b.Remaining())
	}
	if err := b.Charge(Usage{PromptTokens: 30, CompletionTokens: 10}); err != nil {
		t.Fatal(err)
	}
	// Exactly at the limit: the next step may not start.
	err := b.Check()
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("error = %v", err)
	}
	var budget *BudgetError
	if !errors.As(err, &budget) || budget.Limit != 100 || budget.Used != 100 {
		t.Errorf("budget error = %+v", budget)
	}
	if !strings.Contains(err.Error(), "screen -> tap -> screen") {
		t.Errorf("message = %q", err.Error())
	}
	b.Reset()
	if err := b.Check(); err != nil || b.Used() != 0 {
		t.Errorf("after reset: used=%d err=%v", b.Used(), err)
	}
}

func TestBudgetOverLimit(t *testing.T) {
	b := NewBudget(10)
	err := b.Charge(Usage{TotalTokens: 11})
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("error = %v", err)
	}
	if b.Remaining() != 0 {
		t.Errorf("remaining = %d", b.Remaining())
	}
}

func TestBudgetUnlimitedAndNil(t *testing.T) {
	unlimited := NewBudget(0)
	if err := unlimited.Charge(Usage{TotalTokens: 1 << 20}); err != nil {
		t.Errorf("unlimited budget refused: %v", err)
	}
	if unlimited.Remaining() != -1 {
		t.Errorf("remaining = %d", unlimited.Remaining())
	}
	var none *Budget
	if err := none.Check(); err != nil {
		t.Errorf("nil check = %v", err)
	}
	if err := none.Charge(Usage{TotalTokens: 5}); err != nil {
		t.Errorf("nil charge = %v", err)
	}
	if none.Remaining() != -1 || none.Used() != 0 {
		t.Errorf("nil budget = %d/%d", none.Used(), none.Remaining())
	}
}

func TestEstimateTokens(t *testing.T) {
	msgs := []Message{
		UserMessage("12345678", Image{MIME: "image/png", Data: []byte("png")}),
		{Role: RoleAssistant, ToolCalls: []ToolCall{{Name: "t", Arguments: "{}"}}},
	}
	got := EstimateTokens(msgs)
	want := 2 + ImageTokenEstimate + 1 + 1
	if got != want {
		t.Errorf("EstimateTokens = %d, want %d", got, want)
	}
	if EstimateTokens(nil) != 0 {
		t.Error("empty conversation has tokens")
	}
}

func TestAgentStopsAtBudget(t *testing.T) {
	provider := &scriptProvider{responses: []Response{
		{Message: toolCallResponse("t", `{}`).Message, Usage: Usage{TotalTokens: 10}},
		{Message: toolCallResponse("t", `{}`).Message, Usage: Usage{TotalTokens: 10}},
		textResponse("never reached"),
	}}
	tools := &fakeTools{result: "ok"}
	agent := &Agent{Provider: provider, Model: "fake", Tools: tools, Budget: NewBudget(15)}
	_, err := agent.Ask(context.Background(), "loop")
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("error = %v", err)
	}
	// The first tool ran; the second call would cross the budget, so it did
	// not run and no further screen request was made.
	if len(tools.calls) != 1 {
		t.Errorf("tool calls = %d, want 1", len(tools.calls))
	}
	if len(provider.requests) != 2 {
		t.Errorf("model requests = %d, want 2", len(provider.requests))
	}
}

func TestAgentBudgetStopsBeforeTheFirstRequest(t *testing.T) {
	b := NewBudget(5)
	if err := b.Charge(Usage{TotalTokens: 5}); err != nil {
		t.Fatal(err)
	}
	provider := &scriptProvider{responses: []Response{textResponse("should not run")}}
	agent := &Agent{Provider: provider, Model: "fake", Budget: b}
	if _, err := agent.Ask(context.Background(), "hi"); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("error = %v", err)
	}
	if len(provider.requests) != 0 {
		t.Errorf("the model was asked after the budget was spent")
	}
}

func TestAgentChargesEstimatedUsage(t *testing.T) {
	// The script provider reports no usage; the estimate must still fill the
	// budget so an endless loop cannot hide from it.
	provider := &scriptProvider{responses: []Response{
		{Message: toolCallResponse("t", `{}`).Message},
	}}
	tools := &fakeTools{result: "ok"}
	b := NewBudget(10)
	agent := &Agent{Provider: provider, Model: "fake", Tools: tools, Budget: b, MaxSteps: 1}
	_, err := agent.Ask(context.Background(), "check")
	if err == nil {
		t.Fatal("the step limit did not fire")
	}
	if b.Used() == 0 {
		t.Errorf("usage was not charged: used = %d", b.Used())
	}
}
