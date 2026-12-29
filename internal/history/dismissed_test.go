// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

// A dismissed reply is out of every view, count and decision, but its row stays
// so that a rescan does not store it again and a mistake can be undone.
func TestDismissedReplyIsOutOfEveryView(t *testing.T) {
	s := newTestStore(t)
	sent := time.Now().Add(-48 * time.Hour)
	if err := s.Add(&Record{ProfileID: "p", BrokerID: "acme", BrokerName: "Acme", Email: "privacy@acme.example", Template: "gdpr", Status: StatusSent, SentAt: sent}); err != nil {
		t.Fatal(err)
	}
	reply := BrokerResponse{ProfileID: "p", BrokerID: "acme", BrokerName: "Acme", ResponseType: "form_required", EmailSubject: "News",
		FormURL: "https://acme.example/form", MessageID: "<news@acme.example>", NeedsReview: true, ReceivedAt: sent.Add(time.Hour)}
	first := reply
	if err := s.AddBrokerResponse(&first); err != nil {
		t.Fatal(err)
	}

	views := map[string]func() (int, error){
		"list":   func() (int, error) { r, err := s.GetBrokerResponses("p", "", false, 10); return len(r), err },
		"all":    func() (int, error) { r, err := s.GetAllBrokerResponses(); return len(r), err },
		"export": func() (int, error) { r, err := s.GetBrokerResponsesForExport("p"); return len(r), err },
		"query": func() (int, error) {
			_, n, err := s.QueryBrokerResponses("p", ResponseQuery{Limit: 10})
			return n, err
		},
		"search": func() (int, error) { r, err := s.MatchingResponseIDs("p", "News"); return len(r), err },
		"stats":  func() (int, error) { r, err := s.GetResponseStats("p"); return r["form_required"], err },
		"forms":  func() (int, error) { r, err := s.GetFormsWithStatus("p"); return len(r), err },
		"thread": func() (int, error) { r, err := s.BrokersByMessageID(); return len(r), err },
		"by id": func() (int, error) {
			r, err := s.GetBrokerResponseByID(first.ID, "p")
			if r == nil {
				return 0, err
			}
			return 1, err
		},
		// a broker that answered gets no follow-up letter
		"holds back the follow-up": func() (int, error) {
			r, err := s.FollowUpOriginal("p", "acme")
			if r != nil {
				return 0, err
			}
			return 1, err
		},
	}
	check := func(when string, want int) {
		t.Helper()
		for name, view := range views {
			if got, err := view(); err != nil || got != want {
				t.Errorf("%s: %s = %d, %v, want %d", when, name, got, err, want)
			}
		}
	}

	check("stored", 1)
	if err := s.SetBrokerResponseDismissed(first.ID, "p", true); err != nil {
		t.Fatal(err)
	}
	check("dismissed", 0)
	if _, n, err := s.QueryBrokerResponses("p", ResponseQuery{Dismissed: true, Limit: 10}); err != nil || n != 1 {
		t.Errorf("dismissed list = %d, %v, want 1", n, err)
	}

	again := reply
	if inserted, err := s.AddBrokerResponseIfNew(&again); err != nil || inserted {
		t.Errorf("a rescan stored the dismissed reply again: %v, %v", inserted, err)
	}
	check("rescanned", 0)

	if err := s.SetBrokerResponseDismissed(first.ID, "p", false); err != nil {
		t.Fatal(err)
	}
	check("restored", 1)

	if err := s.SetBrokerResponseDismissed(first.ID, "other", true); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("another profile's reply: %v, want sql.ErrNoRows", err)
	}
}

// Any request counts, a failed one too: its bounce is a real answer.
func TestQueryRepliesFromBrokersNeverContacted(t *testing.T) {
	s := newTestStore(t)
	for id, status := range map[string]Status{"acme": StatusSent, "globex": StatusFailed} {
		if err := s.Add(&Record{ProfileID: "p", BrokerID: id, BrokerName: id, Email: "x@" + id + ".example", Template: "gdpr", Status: status, SentAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"acme", "globex", "linkedin"} {
		if err := s.AddBrokerResponse(&BrokerResponse{ProfileID: "p", BrokerID: id, BrokerName: id, ResponseType: "unknown", ReceivedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := s.QueryBrokerResponses("p", ResponseQuery{NotContacted: true, Limit: 10})
	if err != nil || len(got) != 1 || got[0].BrokerID != "linkedin" {
		t.Errorf("never contacted = %+v, %v, want linkedin only", got, err)
	}
}
