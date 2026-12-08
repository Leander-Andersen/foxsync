package localui

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type qView struct {
	Items []addItem `json:"items"`
	Fin   int       `json:"finished"`
}

func getQueue(t *testing.T, srv *Server) qView {
	t.Helper()
	resp, body := do(t, srv, "GET", "/local-api/queue", map[string]string{"Authorization": "Bearer " + srv.Token}, "")
	if resp.StatusCode != 200 {
		t.Fatalf("queue: %d %s", resp.StatusCode, body)
	}
	var v qView
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The queue lives in the agent: a page reload (a fresh GET) sees the waiting items and the progress of the running one,
// items run one at a time in order, a failure is kept with its message, and the server counts as busy meanwhile.
func TestAddQueueSurvivesReload(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	release := make(chan struct{})
	var order []string
	var omu sync.Mutex
	srv.addRun = func(it *addItem) error {
		srv.addq.update(it, func(i *addItem) { i.Line = "Copying files" })
		omu.Lock()
		order = append(order, it.Name)
		omu.Unlock()
		<-release
		if it.Name == "Shop" {
			return errors.New("browser is open")
		}
		return nil
	}
	const idA, idB = "01HZX0000000000000000000A0", "01HZX0000000000000000000B0"
	if !srv.addq.enqueue(idA, "Work", "firefox") || !srv.addq.enqueue(idB, "Shop", "waterfox") {
		t.Fatal("enqueue refused")
	}
	if srv.addq.enqueue(idA, "Work", "firefox") {
		t.Fatal("the same profile and browser was queued twice")
	}
	srv.startAddQueue()
	srv.startAddQueue() // a second start does nothing
	waitFor(t, "the first job to run", func() bool {
		v := getQueue(t, srv)
		return len(v.Items) == 2 && v.Items[0].State == qWorking && v.Items[0].Line == "Copying files"
	})
	// "reload": a new request sees the same list
	v := getQueue(t, srv)
	if v.Items[1].State != qWaiting || v.Items[1].Name != "Shop" {
		t.Fatalf("second item: %+v", v.Items[1])
	}
	if !srv.busy() {
		t.Fatal("the server must not be idle while adds are queued")
	}
	if srv.addq.remove(v.Items[0].ID) {
		t.Fatal("a running item cannot be removed")
	}
	release <- struct{}{}
	waitFor(t, "the second job to run", func() bool { return getQueue(t, srv).Items[1].State == qWorking })
	release <- struct{}{}
	waitFor(t, "the queue to finish", func() bool { return !srv.busy() })
	v = getQueue(t, srv)
	if v.Items[0].State != qDone || v.Items[1].State != qFailed || !strings.Contains(v.Items[1].Error, "browser is open") || v.Fin != 2 {
		t.Fatalf("final state: %+v", v)
	}
	omu.Lock()
	defer omu.Unlock()
	if strings.Join(order, ",") != "Work,Shop" {
		t.Fatalf("order %v", order)
	}
	// try again, then dismiss
	if !srv.addq.retry(v.Items[1].ID) {
		t.Fatal("retry refused")
	}
	srv.addRun = func(it *addItem) error { return nil }
	srv.startAddQueue()
	waitFor(t, "the retry", func() bool { return !srv.busy() && getQueue(t, srv).Items[1].State == qDone })
	srv.addq.clearFinished()
	if n := len(getQueue(t, srv).Items); n != 0 {
		t.Fatalf("%d items left after dismiss", n)
	}
}

// A worker that has just found the queue empty must not swallow the next enqueue: the item has to run every time
// (the old code reset "running" after the worker left the lock, so an enqueue in between never started a worker).
func TestAddQueueNoLostWakeup(t *testing.T) {
	srv := &Server{jobs: newJobStore()}
	srv.addRun = func(it *addItem) error { return nil }
	const ulid = "01HZX0000000000000000000A0"
	for n := 0; n < 5000; n++ {
		if !srv.addq.enqueue(ulid, "Work", "firefox") {
			t.Fatalf("iteration %d: enqueue refused (a previous item never finished)", n)
		}
		srv.startAddQueue()
		deadline := time.Now().Add(5 * time.Second)
		for srv.addq.active() {
			if time.Now().After(deadline) {
				t.Fatalf("iteration %d: item never ran (lost wakeup)", n)
			}
			time.Sleep(50 * time.Microsecond)
		}
		srv.addq.clearFinished()
	}
}

// Deterministic form of the same bug: the moment the worker learns that the queue is empty it must no longer count as
// running, in the same critical section. Otherwise an enqueue right after sees "running" and starts nobody.
func TestAddQueueWorkerStopsWhereItFindsNothing(t *testing.T) {
	var q addQueue
	q.running = true // a worker is in its loop
	if q.next() != nil {
		t.Fatal("empty queue returned an item")
	}
	if q.running {
		t.Fatal("the worker still counts as running after it found the queue empty")
	}
	q.enqueue("01HZX0000000000000000000A0", "Work", "firefox")
	q.running = true
	if it := q.next(); it == nil || !q.running {
		t.Fatal("a waiting item must be returned and the worker keeps running")
	}
}
