package ucp

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// change is a call that has changed something, or is still at it.
type change struct {
	content  [sha256.Size]byte // of what was sent
	finished chan struct{}     // closed when the answer is there
	answer   answer
	err      error
}

// exampleKeys are in the documents of UCP and in many other texts. Models like to
// copy them.
var exampleKeys = []string{
	"550e8400-e29b-41d4-a716-446655440000", "660e8400-e29b-41d4-a716-446655440001", "7c9e6679-7425-40de-944b-e07fc1f90ae7",
	"123e4567-e89b-12d3-a456-426614174000", "f47ac10b-58cc-4372-a567-0e02b2c3d479", "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
	"00000000-0000-0000-0000-000000000000",
}

// once makes a change, or gives the same answer as before if the agent sends
// the same key again. It does that when an answer got lost on the way.
func (d *Door) once(ctx context.Context, op operation, c call) (answer, error) {
	// The change goes on when the agent does not wait for it. So the answer is
	// there when the agent asks again.
	ctx = context.WithoutCancel(ctx)
	switch {
	case c.key == "":
		return d.do(ctx, op, c)
	case len(c.id)+len(c.key) > 255: // both are kept
		return answer{}, invalid("This id or this idempotency key is too long. The id comes from the shop, and the key is a new random UUID.")
	case c.id == "" && (len(c.key) < 22 || slices.Contains(exampleKeys, strings.ToLower(c.key))):
		// All agents share one profile, so for something that has no id yet, the
		// key is all that tells two agents apart.
		return answer{}, invalid("This idempotency key is easy to guess, and another agent may have the same one. Use a new random UUID.")
	}
	name := op.name + " " + c.id + " " + c.key
	mine := &change{content: sha256.Sum256(c.body), finished: make(chan struct{}), err: errors.New("a call was not finished")}
	first, _ := d.done.Change(name, func(earlier *change, found bool) (*change, error) {
		if found {
			return earlier, nil
		}
		return mine, nil
	})
	if first != mine {
		if first.content != mine.content {
			return answer{}, &refusal{
				status: http.StatusConflict, Code: "idempotency_conflict",
				Text: "This idempotency key was used for another call. Use a new random UUID for each change.",
			}
		}
		<-first.finished
		return first.answer, first.err
	}
	defer func() {
		if mine.err != nil {
			d.done.Delete(name) // so that the agent can try again
		}
		close(mine.finished)
	}()
	mine.answer, mine.err = d.do(ctx, op, c)
	return mine.answer, mine.err
}
