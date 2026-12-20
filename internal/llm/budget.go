package llm

import (
	"errors"
	"fmt"
	"sync"
)

// ErrBudgetExceeded is the target of a BudgetError: the session has spent its
// token budget.
var ErrBudgetExceeded = errors.New("token budget exhausted")

// ImageTokenEstimate is the flat cost of one image when a token count has to
// be estimated. Servers price a picture by its tiles, but a flat number is
// enough to keep a budget honest.
const ImageTokenEstimate = 256

// BudgetError stops an agent session that has spent its token budget. It is a
// clear end, not a retryable fault: the loop must not go on with
// screen -> tap -> screen.
type BudgetError struct {
	// Limit is the budget in tokens.
	Limit int
	// Used is what the session spent, including the answer that crossed the
	// limit.
	Used int
}

// Error implements error.
func (e *BudgetError) Error() string {
	return fmt.Sprintf("token budget exhausted: %d of %d tokens used; the agent stopped instead of repeating screen -> tap -> screen. Start a new session or raise the budget", e.Used, e.Limit)
}

// Is makes errors.Is(err, ErrBudgetExceeded) true.
func (e *BudgetError) Is(target error) bool { return target == ErrBudgetExceeded }

// Budget bounds the tokens one agent session may spend across steps and Ask
// calls. A nil *Budget is unlimited. It is safe for concurrent use.
type Budget struct {
	mu    sync.Mutex
	limit int
	used  int
}

// NewBudget builds a budget. A limit of zero or less means unlimited.
func NewBudget(limit int) *Budget { return &Budget{limit: limit} }

// Limit returns the budget in tokens, or zero when it is unlimited.
func (b *Budget) Limit() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit
}

// Used returns the tokens spent so far.
func (b *Budget) Used() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

// Remaining returns the tokens left. It is -1 for an unlimited budget and
// never negative for a limited one.
func (b *Budget) Remaining() int {
	if b == nil {
		return -1
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return -1
	}
	if left := b.limit - b.used; left > 0 {
		return left
	}
	return 0
}

// Reset starts the session over.
func (b *Budget) Reset() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.used = 0
	b.mu.Unlock()
}

// Check reports whether the session may make another request.
func (b *Budget) Check() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit > 0 && b.used >= b.limit {
		return &BudgetError{Limit: b.limit, Used: b.used}
	}
	return nil
}

// Charge adds one answer's usage. It returns a BudgetError when the budget is
// now over the limit; Check reports the exact-limit case before the next step.
func (b *Budget) Charge(u Usage) error {
	if b == nil {
		return nil
	}
	total := u.TotalTokens
	if total <= 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	if total < 0 {
		total = 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used += total
	if b.limit > 0 && b.used > b.limit {
		return &BudgetError{Limit: b.limit, Used: b.used}
	}
	return nil
}

// EstimateTokens is a rough token count for a conversation, for servers that
// report no usage: about four bytes of text per token and a flat cost per
// image. It is only a fallback, a reported Usage is always preferred.
func EstimateTokens(messages []Message) int {
	total := 0
	for _, m := range messages {
		for _, p := range m.Parts {
			if p.Image != nil {
				total += ImageTokenEstimate
				continue
			}
			total += estimateTextTokens(p.Text)
		}
		for _, call := range m.ToolCalls {
			total += estimateTextTokens(call.Name) + estimateTextTokens(call.Arguments)
		}
	}
	return total
}

// estimateTextTokens counts roughly four bytes per token.
func estimateTextTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	return (len(s) + 3) / 4
}
