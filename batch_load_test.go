package bbolt

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBatchLoad(t *testing.T) {
	const ms = time.Millisecond
	now := time.Unix(1, 0)
	var l batchLoad
	const step = 250 * ms
	require.Equal(t, ms, l.delay(now, ms, 10*ms))
	for _, tc := range []struct {
		after      time.Duration
		calls      int
		busy, want time.Duration
	}{
		{step, 30, 0, ms},       // no contending writer
		{step, 1, 200 * ms, ms}, // one stall
		{step, 20, 150 * ms, 2 * ms},
		{step, 20, 150 * ms, 4 * ms},
		{step, 20, 100 * ms, 4 * ms}, // hysteresis
		{step, 20, 150 * ms, 8 * ms},
		{step, 20, 150 * ms, 10 * ms},
		{step, 20, 150 * ms, 10 * ms},
		{step, 20, 10 * ms, 5 * ms},
		{time.Second, 1000, time.Second, ms}, // stale data
	} {
		l.calls, l.busy = tc.calls, tc.busy
		now = now.Add(tc.after)
		require.Equal(t, tc.want, l.delay(now, ms, 10*ms))
		require.Zero(t, l.calls)
		require.Zero(t, l.busy)
	}
	require.Equal(t, 3*ms, l.delay(now, 3*ms, 4*ms))
	require.Equal(t, 2*ms, l.delay(now, ms, 2*ms))
}

func TestBatchLoadBounds(t *testing.T) {
	const ceiling = time.Duration(math.MaxInt64)
	const floor = ceiling/2 + 1
	now := time.Unix(1, 0)
	var l batchLoad
	require.Equal(t, floor, l.delay(now, floor, ceiling))
	l.calls, l.busy = 8, 125*time.Millisecond
	// No early decision. At the boundary, doubling must not overflow.
	require.Equal(t, floor, l.delay(now.Add(249*time.Millisecond), floor, ceiling))
	require.Equal(t, ceiling, l.delay(now.Add(250*time.Millisecond), floor, ceiling))
}

func TestAdaptiveBatch(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "batch.db"), 0600, nil)
	require.NoError(t, err)
	defer db.Close()
	db.MaxBatchSize = 4
	for _, d := range []time.Duration{0, -1, db.MaxBatchDelay, 2 * db.MaxBatchDelay} {
		db.MinBatchDelay = d
		require.NoError(t, db.Batch(func(*Tx) error { return nil }))
		require.Zero(t, db.batchLoad)
	}
	db.MinBatchDelay = time.Millisecond
	bad := errors.New("reject")
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := db.Batch(func(tx *Tx) error {
				b, err := tx.CreateBucketIfNotExists([]byte("data"))
				if err != nil {
					return err
				}
				if err = b.Put([]byte(fmt.Sprint(i)), []byte("committed")); err != nil {
					return err
				}
				if i%8 == 0 {
					return bad
				}
				return nil
			})
			if i%8 == 0 && errors.Is(err, bad) {
				return
			}
			if i%8 == 0 || err != nil {
				errs <- fmt.Errorf("call %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	require.NoError(t, db.View(func(tx *Tx) error {
		b := tx.Bucket([]byte("data"))
		for i := range 64 {
			if (b.Get([]byte(fmt.Sprint(i))) != nil) != (i%8 != 0) {
				return fmt.Errorf("unexpected key state for %d", i)
			}
		}
		for err := range tx.Check() {
			if err != nil {
				return err
			}
		}
		return nil
	}))
}

func TestAdaptiveBatchSingleWriter(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "batch.db"), 0600, nil)
	require.NoError(t, err)
	defer db.Close()
	db.MinBatchDelay = time.Millisecond

	// Neither the rejected batch nor its solo retry contributes a sample.
	rejected := errors.New("rejected")
	require.ErrorIs(t, db.Batch(func(*Tx) error { return rejected }), rejected)
	require.Zero(t, db.batchLoad.calls)

	require.NoError(t, db.Batch(func(*Tx) error { return nil }))
	require.Equal(t, 1, db.batchLoad.calls)
	require.Zero(t, db.batchLoad.busy)
}
