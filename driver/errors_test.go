//go:build cgo && typedb

package driver

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestWithQuery_AttachesQueryToDriverError(t *testing.T) {
	query := "match $x isa thing;"
	err := withQuery(&DriverError{Message: "compile failed"}, query)

	var driverErr *DriverError
	if !errors.As(err, &driverErr) {
		t.Fatalf("expected DriverError, got %T", err)
	}
	if driverErr.Query != query {
		t.Fatalf("expected query %q, got %q", query, driverErr.Query)
	}
	if !strings.Contains(err.Error(), "query:\n"+query) {
		t.Fatalf("expected formatted error to include query, got %q", err.Error())
	}
}

func TestWithQuery_PreservesExistingQuery(t *testing.T) {
	err := withQuery(&DriverError{
		Message: "compile failed",
		Query:   "match $x isa person;",
	}, "match $x isa thing;")

	var driverErr *DriverError
	if !errors.As(err, &driverErr) {
		t.Fatalf("expected DriverError, got %T", err)
	}
	if driverErr.Query != "match $x isa person;" {
		t.Fatalf("expected original query to be preserved, got %q", driverErr.Query)
	}
}

func TestWithQuery_PreservesCallbackErrorIdentity(t *testing.T) {
	want := errors.New("consumer stopped")
	err := withQuery(want, "match $x isa thing;")
	if !errors.Is(err, want) {
		t.Fatalf("callback error identity was lost: %v", err)
	}
}

func TestWithQueryKeepsWrappedDriverErrors(t *testing.T) {
	cause := &DriverError{Message: "failed"}
	wrapped := fmt.Errorf("consume row: %w", cause)
	for _, err := range []error{cause, wrapped} {
		got := withQuery(err, "query")
		if !errors.Is(got, err) || !errors.Is(got, cause) || !strings.HasPrefix(got.Error(), err.Error()) {
			t.Fatalf("lost error context for %v: %v", err, got)
		}
	}
	if cause.Query != "" {
		t.Fatal("withQuery changed the original error")
	}
}
