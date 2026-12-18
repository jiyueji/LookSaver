package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestSearchBookCacheIsUserScoped(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "search-books.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if err := st.CacheSearchBooks(ctx, 7, []CachedSearchBook{
		{Key: "三体|刘慈欣", Data: []byte(`{"key":"三体|刘慈欣","title":"三体"}`)},
	}); err != nil {
		t.Fatalf("cache: %v", err)
	}
	raw, err := st.GetSearchBook(ctx, 7, "三体|刘慈欣")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if string(raw) != `{"key":"三体|刘慈欣","title":"三体"}` {
		t.Fatalf("unexpected data: %s", raw)
	}
	if _, err := st.GetSearchBook(ctx, 8, "三体|刘慈欣"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user should not see cached book, got %v", err)
	}
}
