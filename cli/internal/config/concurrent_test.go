/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package config

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

// TestSetConcurrentWriters verifies parallel read-modify-write cycles all land in valid JSON.
func TestSetConcurrentWriters(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	const writers = 20
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			key := fmt.Sprintf("writer_%02d", n)
			if err := Set(key, fmt.Sprintf("value-%d", n)); err != nil {
				errs <- fmt.Errorf("set %s: %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	values, err := LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	for i := range writers {
		key := fmt.Sprintf("writer_%02d", i)
		want := fmt.Sprintf("value-%d", i)
		if got := Key(values, key); got != want {
			t.Errorf("lost update: %s = %q, want %q", key, got, want)
		}
	}

	// No temp leftovers: writeFileAtomic cleans up after itself.
	matches, _ := filepath.Glob(filepath.Join(home, ".huawei", "devbox", "*.tmp"))
	if len(matches) != 0 {
		t.Errorf("temp files left behind: %v", matches)
	}
}
