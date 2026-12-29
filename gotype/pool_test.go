package gotype

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/CaliLuke/go-typeql/v3/given"
)

// poolTestEntity is a simple entity for pool testing
type poolTestEntity struct {
	BaseEntity
	Name string `typedb:"name,key"`
}

// poolMockConn is a mock connection for pool testing
type poolMockConn struct {
	id     int
	open   atomic.Bool
	closed atomic.Bool
}

type blockingIsOpenConn struct {
	poolMockConn
	started chan struct{}
	release chan struct{}
}

type asyncCloseMockTx struct {
	closed   atomic.Bool
	complete chan error
}

func newAsyncCloseMockTx() *asyncCloseMockTx {
	return &asyncCloseMockTx{complete: make(chan error, 1)}
}

func (m *asyncCloseMockTx) Query(string) ([]map[string]any, error) {
	return nil, nil
}

func (m *asyncCloseMockTx) QueryWithContext(ctx context.Context, query string) ([]map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return m.Query(query)
}

func (m *asyncCloseMockTx) QueryWithRows(query string, _ given.Rows) ([]map[string]any, error) {
	return m.Query(query)
}

func (m *asyncCloseMockTx) QueryWithContextAndRows(ctx context.Context, query string, _ given.Rows) ([]map[string]any, error) {
	return m.QueryWithContext(ctx, query)
}

func (m *asyncCloseMockTx) Commit() error {
	m.closed.Store(true)
	return nil
}

func (m *asyncCloseMockTx) Rollback() error {
	m.closed.Store(true)
	return nil
}

func (m *asyncCloseMockTx) Close() {
	m.CloseAsync(nil)
}

func (m *asyncCloseMockTx) CloseAsync(onDone func(error)) {
	m.closed.Store(true)
	go func() {
		err := <-m.complete
		if onDone != nil {
			onDone(err)
		}
	}()
}

func (m *asyncCloseMockTx) CloseChecked() error {
	m.closed.Store(true)
	return <-m.complete
}

func (m *asyncCloseMockTx) IsOpen() bool {
	return !m.closed.Load()
}

type fixedTxConn struct {
	*poolMockConn
	tx Tx
}

func (c *fixedTxConn) Transaction(string, int) (Tx, error) {
	if !c.open.Load() {
		return nil, errors.New("connection closed")
	}
	return c.tx, nil
}

func newPoolMockConn(id int) *poolMockConn {
	mc := &poolMockConn{id: id}
	mc.open.Store(true)
	return mc
}

func newBlockingIsOpenConn(id int) *blockingIsOpenConn {
	mc := &blockingIsOpenConn{
		poolMockConn: *newPoolMockConn(id),
		started:      make(chan struct{}),
		release:      make(chan struct{}),
	}
	return mc
}

func (mc *poolMockConn) Transaction(dbName string, txType int) (Tx, error) {
	if !mc.open.Load() {
		return nil, errors.New("connection closed")
	}
	// Return a valid mock transaction with no preset responses
	return &mockTx{responses: [][]map[string]any{}}, nil
}

func (mc *poolMockConn) Schema(dbName string) (string, error) {
	if !mc.open.Load() {
		return "", errors.New("connection closed")
	}
	return "define\nentity test;", nil
}

func (mc *poolMockConn) DatabaseCreate(name string) error           { return nil }
func (mc *poolMockConn) DatabaseDelete(name string) error           { return nil }
func (mc *poolMockConn) DatabaseContains(name string) (bool, error) { return true, nil }
func (mc *poolMockConn) DatabaseAll() ([]string, error)             { return []string{"mock"}, nil }

func (mc *poolMockConn) Close() {
	mc.open.Store(false)
	mc.closed.Store(true)
}

func (mc *poolMockConn) IsOpen() bool {
	return mc.open.Load()
}

func (mc *blockingIsOpenConn) IsOpen() bool {
	close(mc.started)
	<-mc.release
	return mc.open.Load()
}

func TestConnPool_GetPut(t *testing.T) {
	connID := 0
	factory := func() (Conn, error) {
		connID++
		return newPoolMockConn(connID), nil
	}

	config := PoolConfig{MinSize: 0, MaxSize: 5}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	// Get a connection
	ctx := context.Background()
	conn1, err := pool.Get(ctx)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	stats := pool.Stats()
	if stats.InUse != 1 || stats.Total != 1 {
		t.Errorf("Stats after Get: got InUse=%d Total=%d, want InUse=1 Total=1", stats.InUse, stats.Total)
	}

	// Return connection to pool
	pool.Put(conn1)

	stats = pool.Stats()
	if stats.Available != 1 || stats.InUse != 0 {
		t.Errorf("Stats after Put: got Available=%d InUse=%d, want Available=1 InUse=0", stats.Available, stats.InUse)
	}

	// Get connection again - should reuse existing one
	conn2, err := pool.Get(ctx)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	// Should be the same connection
	if conn2.(*poolMockConn).id != conn1.(*poolMockConn).id {
		t.Errorf("Expected reused connection, got different connection")
	}

	pool.Put(conn2)
}

func TestConnPool_MaxSize(t *testing.T) {
	connID := 0
	factory := func() (Conn, error) {
		connID++
		return newPoolMockConn(connID), nil
	}

	config := PoolConfig{MinSize: 0, MaxSize: 2, WaitTimeout: 100 * time.Millisecond}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	ctx := context.Background()

	// Get max connections
	conn1, _ := pool.Get(ctx)
	conn2, _ := pool.Get(ctx)

	stats := pool.Stats()
	if stats.Total != 2 {
		t.Errorf("Expected 2 total connections, got %d", stats.Total)
	}

	// Try to get one more - should timeout
	start := time.Now()
	_, err = pool.Get(ctx)
	elapsed := time.Since(start)

	if err != ErrPoolTimeout {
		t.Errorf("Expected ErrPoolTimeout, got %v", err)
	}

	if elapsed < 90*time.Millisecond {
		t.Errorf("Timeout happened too quickly: %v", elapsed)
	}

	// Return a connection and try again - should succeed
	pool.Put(conn1)

	conn3, err := pool.Get(ctx)
	if err != nil {
		t.Errorf("Get after Put failed: %v", err)
	}

	pool.Put(conn2)
	pool.Put(conn3)
}

func TestConnPool_MinSize(t *testing.T) {
	connID := 0
	factory := func() (Conn, error) {
		connID++
		return newPoolMockConn(connID), nil
	}

	config := PoolConfig{MinSize: 3, MaxSize: 10}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	stats := pool.Stats()
	if stats.Available != 3 {
		t.Errorf("Expected 3 pre-warmed connections, got %d", stats.Available)
	}

	if connID != 3 {
		t.Errorf("Expected 3 connections created, got %d", connID)
	}
}

func TestConnPool_InvalidConfig(t *testing.T) {
	factory := func() (Conn, error) {
		return newPoolMockConn(1), nil
	}

	for _, invalid := range []PoolConfig{{MinSize: -1}, {MaxSize: -1}, {WaitTimeout: -1}, {IdleTimeout: -1}} {
		if _, err := NewConnPool(invalid, factory); err == nil {
			t.Errorf("accepted invalid config: %+v", invalid)
		}
	}
	if _, err := NewConnPool(PoolConfig{}, nil); err == nil {
		t.Error("accepted nil factory")
	}
	// MinSize > MaxSize should fail
	config := PoolConfig{MinSize: 10, MaxSize: 5}
	_, err := NewConnPool(config, factory)
	if err == nil {
		t.Error("Expected error for MinSize > MaxSize, got nil")
	}
}

func TestConnPool_FactoryError(t *testing.T) {
	factoryErr := errors.New("connection failed")
	factory := func() (Conn, error) {
		return nil, factoryErr
	}

	config := PoolConfig{MinSize: 2, MaxSize: 5}
	_, err := NewConnPool(config, factory)
	if err == nil {
		t.Error("Expected error from factory failure during pre-warm, got nil")
	}
}

func TestConnPool_DeadConnectionDiscarded(t *testing.T) {
	connID := 0
	factory := func() (Conn, error) {
		connID++
		return newPoolMockConn(connID), nil
	}

	config := PoolConfig{MinSize: 0, MaxSize: 5}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	ctx := context.Background()

	// Get a connection and close it
	conn1, _ := pool.Get(ctx)
	mc := conn1.(*poolMockConn)
	mc.Close()

	// Return dead connection - should be discarded
	pool.Put(conn1)

	stats := pool.Stats()
	if stats.Available != 0 {
		t.Errorf("Expected dead connection to be discarded, got Available=%d", stats.Available)
	}

	// Get another connection - should create a new one
	conn2, err := pool.Get(ctx)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if conn2.(*poolMockConn).id == mc.id {
		t.Error("Expected new connection, got dead connection")
	}

	pool.Put(conn2)
}

func TestConnPool_GetDoesNotHoldMutexDuringIsOpen(t *testing.T) {
	pool := &ConnPool{
		conns:   make([]pooledConn, 0, 1),
		numOpen: 1,
	}

	blockingConn := newBlockingIsOpenConn(1)
	pool.conns = append(pool.conns, pooledConn{conn: blockingConn, idleSince: time.Now()})

	getDone := make(chan struct{})
	go func() {
		defer close(getDone)
		conn, err := pool.Get(context.Background())
		if err != nil {
			t.Errorf("Get failed: %v", err)
			return
		}
		if conn != blockingConn {
			t.Errorf("Get returned unexpected connection")
		}
	}()

	<-blockingConn.started

	putDone := make(chan struct{})
	go func() {
		pool.Put(newPoolMockConn(2))
		close(putDone)
	}()

	select {
	case <-putDone:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Put blocked while Get was waiting in IsOpen")
	}

	close(blockingConn.release)
	<-getDone
}

func TestConnPool_ConcurrentAccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var connID atomic.Int32
		factory := func() (Conn, error) {
			id := connID.Add(1)
			return newPoolMockConn(int(id)), nil
		}

		config := PoolConfig{MinSize: 2, MaxSize: 10}
		pool, err := NewConnPool(config, factory)
		if err != nil {
			t.Fatalf("NewConnPool failed: %v", err)
		}
		defer pool.Close()

		ctx := context.Background()
		var wg sync.WaitGroup

		// Spawn 20 goroutines that each get and put a connection.
		for i := 0; i < 20; i++ {
			wg.Go(func() {
				conn, err := pool.Get(ctx)
				if err != nil {
					t.Errorf("Get failed: %v", err)
					return
				}
				time.Sleep(10 * time.Millisecond)
				pool.Put(conn)
			})
		}

		wg.Wait()

		stats := pool.Stats()
		if stats.InUse != 0 {
			t.Errorf("Expected all connections returned, got InUse=%d", stats.InUse)
		}

		if stats.Total > 10 {
			t.Errorf("Expected max 10 total connections, got %d", stats.Total)
		}
	})
}

func TestConnPool_ContextCancellation(t *testing.T) {
	factory := func() (Conn, error) {
		return newPoolMockConn(1), nil
	}

	config := PoolConfig{MinSize: 0, MaxSize: 1}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	// Get the only connection
	conn1, _ := pool.Get(context.Background())

	// Try to get another with cancelled context
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = pool.Get(ctx)
	if err != context.Canceled {
		t.Errorf("Expected context.Canceled, got %v", err)
	}

	pool.Put(conn1)
}

func TestConnPool_Close(t *testing.T) {
	connID := 0
	var createdConns []*poolMockConn
	factory := func() (Conn, error) {
		connID++
		mc := newPoolMockConn(connID)
		createdConns = append(createdConns, mc)
		return mc, nil
	}

	config := PoolConfig{MinSize: 3, MaxSize: 5}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}

	// Close pool
	pool.Close()

	// All pre-warmed connections should be closed
	for _, mc := range createdConns {
		if !mc.closed.Load() {
			t.Error("Expected connection to be closed after pool.Close()")
		}
	}

	// Get should fail after close
	_, err = pool.Get(context.Background())
	if err != ErrPoolClosed {
		t.Errorf("Expected ErrPoolClosed after Close, got %v", err)
	}
}

func TestConnPool_IdleTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connID := 0
		var createdConns []*poolMockConn
		factory := func() (Conn, error) {
			connID++
			mc := newPoolMockConn(connID)
			createdConns = append(createdConns, mc)
			return mc, nil
		}

		config := PoolConfig{
			MinSize:     2,
			MaxSize:     5,
			IdleTimeout: 100 * time.Millisecond,
		}
		pool, err := NewConnPool(config, factory)
		if err != nil {
			t.Fatalf("NewConnPool failed: %v", err)
		}
		defer pool.Close()

		ctx := context.Background()

		// Create 3 additional connections (total 5).
		conn1, _ := pool.Get(ctx)
		conn2, _ := pool.Get(ctx)
		conn3, _ := pool.Get(ctx)

		// Return them all.
		pool.Put(conn1)
		pool.Put(conn2)
		pool.Put(conn3)

		// Advance the fake clock through the idle timeout and cleaner tick.
		synctest.Sleep(200 * time.Millisecond)
		synctest.Wait()

		stats := pool.Stats()
		if stats.Available < 2 {
			t.Errorf("Expected at least MinSize (2) connections after cleanup, got %d", stats.Available)
		}
		if stats.Available > 3 {
			t.Errorf("Expected idle connections cleaned up, got %d available", stats.Available)
		}
	})
}

func TestConnPool_WaitQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		factory := func() (Conn, error) {
			return newPoolMockConn(1), nil
		}

		config := PoolConfig{MinSize: 0, MaxSize: 1, WaitTimeout: 500 * time.Millisecond}
		pool, err := NewConnPool(config, factory)
		if err != nil {
			t.Fatalf("NewConnPool failed: %v", err)
		}
		defer pool.Close()

		ctx := context.Background()

		// Get the only connection.
		conn1, _ := pool.Get(ctx)

		var wg sync.WaitGroup
		var conn2 Conn
		var getErr error

		wg.Go(func() {
			conn2, getErr = pool.Get(ctx)
		})

		// Wait until the goroutine is blocked in the pool wait queue.
		synctest.Wait()

		stats := pool.Stats()
		if stats.Waiting != 1 {
			t.Errorf("Expected 1 waiting goroutine, got %d", stats.Waiting)
		}

		// Return connection - should satisfy waiter.
		pool.Put(conn1)
		wg.Wait()

		if getErr != nil {
			t.Errorf("Waiter Get failed: %v", getErr)
		}

		if conn2 == nil {
			t.Error("Waiter did not receive connection")
		}

		pool.Put(conn2)
	})
}

func TestConnPool_CloseUnblocksWaiterWithErrPoolClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		factory := func() (Conn, error) {
			return newPoolMockConn(1), nil
		}

		config := PoolConfig{MinSize: 0, MaxSize: 1, WaitTimeout: time.Second}
		pool, err := NewConnPool(config, factory)
		if err != nil {
			t.Fatalf("NewConnPool failed: %v", err)
		}

		conn, err := pool.Get(context.Background())
		if err != nil {
			t.Fatalf("initial Get failed: %v", err)
		}

		var wg sync.WaitGroup
		var gotConn Conn
		var gotErr error

		wg.Go(func() {
			gotConn, gotErr = pool.Get(context.Background())
		})

		synctest.Wait()
		pool.Close()
		wg.Wait()

		if gotConn != nil {
			t.Errorf("expected nil connection after pool close, got %#v", gotConn)
		}
		if gotErr != ErrPoolClosed {
			t.Errorf("expected ErrPoolClosed, got %v", gotErr)
		}

		conn.Close()
	})
}

func TestConnPool_HandoffRacingCloseDoesNotLeak(t *testing.T) {
	// White-box: a waiter is handed a connection by Put, but Close wins the
	// race before the waiter resumes. The waiter must observe the closed
	// pool, discard the connection, and keep numOpen accounting consistent.
	pool := &ConnPool{numOpen: 1}
	waiter := &poolWaiter{result: make(chan poolWaitResult, 1)}
	pool.waitQueue = []*poolWaiter{waiter}

	conn := newPoolMockConn(1)
	pool.Put(conn) // hands off to the waiter (buffered send)
	pool.Close()   // close wins the race before the waiter runs

	got, retry, err := pool.awaitConn(context.Background(), waiter)
	if got != nil || retry {
		t.Fatalf("awaitConn after close: got conn=%#v retry=%v, want nil/false", got, retry)
	}
	if err != ErrPoolClosed {
		t.Fatalf("expected ErrPoolClosed, got %v", err)
	}
	if !conn.closed.Load() {
		t.Fatal("expected connection to be closed after close wins the race")
	}
	if stats := pool.Stats(); stats.Waiting != 0 || stats.Available != 0 || stats.Total != 0 {
		t.Fatalf("expected empty pool stats after close, got %+v", stats)
	}
}

func TestNewDatabaseWithPool(t *testing.T) {
	ClearRegistry()
	if err := Register[poolTestEntity](); err != nil {
		t.Fatal(err)
	}

	connID := 0
	factory := func() (Conn, error) {
		connID++
		return newPoolMockConn(connID), nil
	}

	config := DefaultPoolConfig()
	config.MinSize = 2
	config.MaxSize = 5

	db, err := NewDatabaseWithPool(config, "testdb", factory)
	if err != nil {
		t.Fatalf("NewDatabaseWithPool failed: %v", err)
	}
	defer db.Close()

	// Should have pre-warmed connections
	if connID != 2 {
		t.Errorf("Expected 2 pre-warmed connections, got %d", connID)
	}

	// Should be able to open transaction
	tx, err := db.Transaction(WriteTransaction)
	if err != nil {
		t.Fatalf("Transaction failed: %v", err)
	}
	defer tx.Close()

	// Should be able to get schema
	ctx := context.Background()
	schema, err := db.Schema(ctx)
	if err != nil {
		t.Fatalf("Schema failed: %v", err)
	}

	if schema == "" {
		t.Error("Expected non-empty schema")
	}
}

func TestPooledTx_ReturnsConnectionOnClose(t *testing.T) {
	factory := func() (Conn, error) {
		return newPoolMockConn(1), nil
	}

	config := PoolConfig{MinSize: 1, MaxSize: 2}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	adapter := &poolConnAdapter{pool: pool}

	// Open transaction
	tx, err := adapter.Transaction("testdb", 0)
	if err != nil {
		t.Fatalf("Transaction failed: %v", err)
	}

	stats := pool.Stats()
	if stats.InUse != 1 {
		t.Errorf("Expected 1 in-use connection, got %d", stats.InUse)
	}

	// Close transaction - should return connection to pool
	tx.Close()

	stats = pool.Stats()
	if stats.InUse != 0 {
		t.Errorf("Expected connection returned after tx.Close(), got InUse=%d", stats.InUse)
	}
	if stats.Available != 1 {
		t.Errorf("Expected connection available after tx.Close(), got Available=%d", stats.Available)
	}
}

type callbackRequiredTx struct{ mockTx }

func (tx *callbackRequiredTx) CloseAsync(done func(error)) {
	tx.Close()
	done(nil)
}

func TestPooledTx_CloseSuppliesCallback(t *testing.T) {
	underlying := &callbackRequiredTx{}
	pool, err := NewConnPool(PoolConfig{MaxSize: 1}, func() (Conn, error) {
		return &fixedTxConn{poolMockConn: newPoolMockConn(1), tx: underlying}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := (&poolConnAdapter{pool: pool}).Transaction("testdb", 0)
	if err != nil {
		t.Fatal(err)
	}
	tx.Close()
	if !underlying.closed || pool.Stats().Available != 1 {
		t.Fatal("close must return the connection")
	}
}

func TestPooledTx_CloseAsyncReturnsConnectionImmediately(t *testing.T) {
	asyncTx := newAsyncCloseMockTx()
	factory := func() (Conn, error) {
		return &fixedTxConn{poolMockConn: newPoolMockConn(1), tx: asyncTx}, nil
	}

	pool, err := NewConnPool(PoolConfig{MinSize: 1, MaxSize: 1}, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	adapter := &poolConnAdapter{pool: pool}
	tx, err := adapter.Transaction("testdb", 0)
	if err != nil {
		t.Fatalf("Transaction failed: %v", err)
	}

	done := make(chan error, 1)
	tx.(interface{ CloseAsync(func(error)) }).CloseAsync(func(err error) {
		done <- err
	})

	if stats := pool.Stats(); stats.InUse != 0 || stats.Available != 1 {
		t.Fatalf("connection not returned immediately after async close: stats=%+v", stats)
	}

	asyncTx.complete <- errors.New("close failed")

	if err := <-done; err == nil || err.Error() != "close failed" {
		t.Fatalf("CloseAsync callback error = %v, want close failed", err)
	}
}

func TestPooledTx_CloseCheckedReturnsConnection(t *testing.T) {
	asyncTx := newAsyncCloseMockTx()
	factory := func() (Conn, error) {
		return &fixedTxConn{poolMockConn: newPoolMockConn(1), tx: asyncTx}, nil
	}

	pool, err := NewConnPool(PoolConfig{MinSize: 1, MaxSize: 1}, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	adapter := &poolConnAdapter{pool: pool}
	tx, err := adapter.Transaction("testdb", 0)
	if err != nil {
		t.Fatalf("Transaction failed: %v", err)
	}

	closeErr := errors.New("checked close failed")
	go func() { asyncTx.complete <- closeErr }()
	err = tx.(interface{ CloseChecked() error }).CloseChecked()
	if !errors.Is(err, closeErr) {
		t.Fatalf("CloseChecked error = %v, want %v", err, closeErr)
	}
	if stats := pool.Stats(); stats.InUse != 0 || stats.Available != 1 {
		t.Fatalf("connection not returned after CloseChecked: stats=%+v", stats)
	}
}

func TestPooledTx_ReturnsConnectionOnCommit(t *testing.T) {
	factory := func() (Conn, error) {
		return newPoolMockConn(1), nil
	}

	config := PoolConfig{MinSize: 1, MaxSize: 2}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	adapter := &poolConnAdapter{pool: pool}

	tx, err := adapter.Transaction("testdb", 1)
	if err != nil {
		t.Fatalf("Transaction failed: %v", err)
	}

	// Commit - should return connection
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	stats := pool.Stats()
	if stats.Available != 1 {
		t.Errorf("Expected connection available after Commit, got %d", stats.Available)
	}
}

// failingLifecycleTx is a transaction whose Commit or Rollback fails. With
// staysOpen it models a failure that leaves the transaction usable, such as
// driver.ErrTransactionBusy during a stream callback or a failed rollback.
type failingLifecycleTx struct {
	*mockTx
	err       error
	staysOpen bool
}

func (m *failingLifecycleTx) Commit() error   { return m.fail() }
func (m *failingLifecycleTx) Rollback() error { return m.fail() }

func (m *failingLifecycleTx) fail() error {
	if !m.staysOpen {
		m.closed = true
	}
	return m.err
}

// newFailingPooledTx opens a pooled transaction over a single-connection pool.
func newFailingPooledTx(t *testing.T, failing *failingLifecycleTx) (*ConnPool, *poolMockConn, Tx) {
	t.Helper()
	conn := newPoolMockConn(1)
	pool, err := NewConnPool(PoolConfig{MaxSize: 1}, func() (Conn, error) {
		return &fixedTxConn{poolMockConn: conn, tx: failing}, nil
	})
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	t.Cleanup(pool.Close)
	tx, err := (&poolConnAdapter{pool: pool}).Transaction("testdb", 1)
	if err != nil {
		t.Fatalf("Transaction failed: %v", err)
	}
	return pool, conn, tx
}

// A failed Commit or Rollback that leaves the transaction open must keep its
// connection checked out: returning it would let the pool hand it out, reap
// it as idle, or close it (driver.Driver.Close closes every open transaction)
// while the caller still uses the transaction.
func TestPooledTx_FailedLifecycleCallKeepsOpenTransactionsConnection(t *testing.T) {
	errBusy := errors.New("transaction busy")
	for _, tc := range []struct {
		name string
		call func(Tx) error
	}{
		{"commit", Tx.Commit},
		{"rollback", Tx.Rollback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, conn, tx := newFailingPooledTx(t, &failingLifecycleTx{mockTx: &mockTx{}, err: errBusy, staysOpen: true})

			if err := tc.call(tx); !errors.Is(err, errBusy) {
				t.Fatalf("%s error = %v, want %v", tc.name, err, errBusy)
			}
			if stats := pool.Stats(); stats.InUse != 1 || stats.Available != 0 {
				t.Fatalf("open transaction's connection returned to the pool: stats=%+v", stats)
			}

			pool.Close()
			if conn.closed.Load() {
				t.Fatal("pool closed the connection of a transaction that is still open")
			}

			tx.Close()
			if !conn.closed.Load() {
				t.Fatal("connection not released after the transaction closed")
			}
		})
	}
}

// A failed Commit or Rollback that ends the transaction (the driver's commit
// consumes the native handle on failure) still returns the connection.
func TestPooledTx_FailedLifecycleCallReturnsEndedTransactionsConnection(t *testing.T) {
	errCommit := errors.New("commit failed")
	for _, tc := range []struct {
		name string
		call func(Tx) error
	}{
		{"commit", Tx.Commit},
		{"rollback", Tx.Rollback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _, tx := newFailingPooledTx(t, &failingLifecycleTx{mockTx: &mockTx{}, err: errCommit})

			if err := tc.call(tx); !errors.Is(err, errCommit) {
				t.Fatalf("%s error = %v, want %v", tc.name, err, errCommit)
			}
			if stats := pool.Stats(); stats.InUse != 0 || stats.Available != 1 {
				t.Fatalf("ended transaction's connection not returned: stats=%+v", stats)
			}
		})
	}
}

func TestPoolConnAdapter_TransactionContext_UsesCallerContext(t *testing.T) {
	factory := func() (Conn, error) {
		return newPoolMockConn(1), nil
	}

	config := PoolConfig{MinSize: 0, MaxSize: 1}
	pool, err := NewConnPool(config, factory)
	if err != nil {
		t.Fatalf("NewConnPool failed: %v", err)
	}
	defer pool.Close()

	adapter := &poolConnAdapter{pool: pool}
	conn, err := pool.Get(context.Background())
	if err != nil {
		t.Fatalf("initial Get failed: %v", err)
	}
	defer pool.Put(conn)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = adapter.TransactionContext(ctx, "testdb", 0)
	if err == nil {
		t.Fatal("expected TransactionContext to fail for cancelled ctx")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
