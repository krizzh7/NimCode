package integration

import (
	"context"
	"testing"
)

func TestInboxRouting(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.CreateGroup(ctx, "team", "/ws"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ses_1", "ses_2", "ses_3"} {
		s.Join(ctx, "team", id, id, "")
	}
	s.Send(ctx, "team", "ses_2", "ses_1", "", "direct for one")
	s.Send(ctx, "team", "ses_3", "ses_2", "", "direct for two")
	s.Send(ctx, "team", "ses_3", "", "", "broadcast")
	s.Send(ctx, "team", "ses_1", "ses_2", "", "my own message")

	inbox, err := s.Inbox(ctx, "team", "ses_1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 2 {
		t.Fatalf("inbox: %+v", inbox)
	}
	if inbox[0].Content != "direct for one" || inbox[1].Content != "broadcast" {
		t.Fatalf("wrong messages or order: %+v", inbox)
	}
	for _, msg := range inbox {
		if msg.From == "ses_1" {
			t.Fatal("own message was delivered")
		}
	}
	limited, _ := s.Inbox(ctx, "team", "ses_1", 1)
	if len(limited) != 1 || limited[0].Content != "broadcast" {
		t.Fatalf("limit should keep the newest: %+v", limited)
	}
	if _, err := s.Inbox(ctx, "missing", "ses_1", 5); err == nil {
		t.Fatal("missing group accepted")
	}
}
