package http

import (
	"context"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
)

// TestCheckoutWindowValidationMatrix pins PR-09 item 79's rules on create:
// both-or-neither, open <= close (PR-06), and checkout_open at/after
// attendance_open (new). No upper relation to attendance_close: checkout
// legitimately runs past it.
func TestCheckoutWindowValidationMatrix(t *testing.T) {
	cases := []struct {
		name        string
		open, close string
		wantMsg     string // "" = accepted
	}{
		{"both blank accepted", "", "", ""},
		{"only open", "2027-01-10T12:00", "", msgCheckoutPair},
		{"only close", "", "2027-01-10T13:00", msgCheckoutPair},
		{"reversed", "2027-01-10T13:30", "2027-01-10T13:00", msgCheckoutOrder},
		{"before attendance open", "2027-01-10T07:00", "2027-01-10T09:00", msgCheckoutBeforeOpen},
		{"at attendance open accepted", "2027-01-10T08:00", "2027-01-10T09:00", ""},
		{"past attendance close accepted", "2027-01-10T12:00", "2027-01-10T13:00", ""},
		{"equal ends accepted", "2027-01-10T12:00", "2027-01-10T12:00", ""},
		{"bad checkout time", "nope", "2027-01-10T13:00", msgEventInvalidTime},
	}
	for _, c := range cases {
		s, store := newAuthServer(t)
		cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
		form := baseEventForm()
		form.Set("checkout_open", c.open)
		form.Set("checkout_close", c.close)
		rec := adminPost(s, "/admin/events", cookie, form)
		if c.wantMsg == "" {
			if rec.Code != 303 {
				t.Errorf("%s: create = %d %.200q, want 303", c.name, rec.Code, rec.Body.String())
				continue
			}
			ev, ok := eventByName(t, store, "Characterization Event")
			if !ok {
				t.Errorf("%s: event not stored", c.name)
				continue
			}
			if c.open == "" && (ev.CheckoutOpen != nil || ev.CheckoutClose != nil) {
				t.Errorf("%s: blank pair must store nulls, got %v/%v", c.name, ev.CheckoutOpen, ev.CheckoutClose)
			}
			continue
		}
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), c.wantMsg) {
			t.Errorf("%s: create = %d %.200q, want 400 %q", c.name, rec.Code, rec.Body.String(), c.wantMsg)
		}
		if _, ok := eventByName(t, store, "Characterization Event"); ok {
			t.Errorf("%s: invalid checkout window must not store the event", c.name)
		}
	}
}

// TestEventEditCheckoutPrefillBlankClearsAndOmissionPreserves pins the
// three edit states: stored values prefill (seconds kept), a posted blank
// pair clears to null, and a form omitting both keys preserves (PR-06
// dormant rule for programmatic callers).
func TestEventEditCheckoutPrefillBlankClearsAndOmissionPreserves(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ctx := context.Background()
	open := authTestNow.Add(2*time.Hour + 42*time.Second)
	close := authTestNow.Add(3 * time.Hour)
	ev.CheckoutOpen, ev.CheckoutClose = &open, &close
	if err := store.UpdateEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)

	// Prefill renders seconds (42) like the other windows.
	body := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie).Body.String()
	if !strings.Contains(body, `name="checkout_open" value="`+open.Format("2006-01-02T15:04:05")+`"`) {
		t.Fatalf("edit form must prefill checkout_open with seconds:\n%.600q", body)
	}

	// Posted blank pair clears the window.
	form := editFormFor(ev)
	form.Set("checkout_open", "")
	form.Set("checkout_close", "")
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form); rec.Code != 303 {
		t.Fatalf("blank-pair edit = %d %.200q", rec.Code, rec.Body.String())
	}
	updated, err := store.GetEventByID(ctx, ev.ID)
	if err != nil || updated.CheckoutOpen != nil || updated.CheckoutClose != nil {
		t.Fatalf("blank pair must clear checkout window: %+v (%v)", updated, err)
	}

	// Omission preserves: restore a window, then edit without the keys.
	ev.CheckoutOpen, ev.CheckoutClose = &open, &close
	if err := store.UpdateEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	form = editFormFor(ev) // no checkout keys at all
	if _, ok := form["checkout_open"]; ok {
		t.Fatal("test form must omit checkout keys")
	}
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form); rec.Code != 303 {
		t.Fatalf("omission edit = %d %.200q", rec.Code, rec.Body.String())
	}
	updated, err = store.GetEventByID(ctx, ev.ID)
	if err != nil || updated.CheckoutOpen == nil || !updated.CheckoutOpen.Equal(open) ||
		updated.CheckoutClose == nil || !updated.CheckoutClose.Equal(close) {
		t.Fatalf("omission must preserve checkout window: %+v (%v)", updated, err)
	}

	// Detail surfaces the window when set.
	body = adminGet(s, "/admin/events/"+itoa(ev.ID), cookie).Body.String()
	// authTestNow is 08:00 UTC; open = +2h42s → 10:00:42 AM, close 11:00 AM.
	for _, want := range []string{"Checkout opens", "Dec 13, 2026 10:00:42 AM", "Checkout closes", "Dec 13, 2026 11:00:00 AM"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail missing checkout %q:\n%.600q", want, body)
		}
	}
}
