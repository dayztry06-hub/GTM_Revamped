package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// hz_forensic is the mapper side of the touch forensics. It writes what the
// mapper decided (keys, wheel touch down/up, every wheel position it sent, the
// release grace) with CLOCK_MONOTONIC timestamps, the same clock getevent -t
// prints, so a capture of the panel taken at the same time lines up with it to
// the millisecond. Only the WASD wheel and touch down/up are logged: nothing
// about the camera drag, nothing per frame of a hold.
//
// File: forensic_<date>_<time>.csv next to the layout file, columns
// t,ev,id,x,y,info. Positions are screen pixels. Capped at HUMANIZE.FORENSIC_MAX_MB.
type hz_forensic_log struct {
	on  atomic.Bool
	mu  sync.Mutex
	f   *os.File
	w   *bufio.Writer
	n   int64
	max int64
}

var hz_fx hz_forensic_log

// hz_mono is CLOCK_MONOTONIC in seconds.
func hz_mono() float64 {
	var ts syscall.Timespec
	if _, _, e := syscall.Syscall(syscall.SYS_CLOCK_GETTIME, 1, uintptr(unsafe.Pointer(&ts)), 0); e != 0 {
		return float64(time.Now().UnixNano()) / 1e9
	}
	return float64(ts.Sec) + float64(ts.Nsec)/1e9
}

func (l *hz_forensic_log) enabled() bool { return l.on.Load() }

// start opens the file once; later calls (config hot reload) only return its path.
func (l *hz_forensic_log) start(dir string, max_mb int) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		return l.f.Name(), nil
	}
	name := filepath.Join(dir, "forensic_"+time.Now().Format("20060102_150405")+".csv")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if max_mb < 1 {
		max_mb = 1
	}
	l.f, l.w, l.max = f, bufio.NewWriterSize(f, 64<<10), int64(max_mb)<<20
	fmt.Fprintf(l.w, "# forensic v1 mono_start=%.6f wall=%s clock=CLOCK_MONOTONIC (same as getevent -t)\nt,ev,id,x,y,info\n", hz_mono(), time.Now().Format(time.RFC3339))
	l.on.Store(true)
	go func() {
		for {
			select {
			case <-global_close_signal:
				l.mu.Lock()
				l.on.Store(false)
				l.w.Flush()
				l.f.Close()
				l.mu.Unlock()
				return
			case <-time.After(time.Second):
				l.mu.Lock()
				l.w.Flush()
				l.mu.Unlock()
			}
		}
	}()
	return name, nil
}

// note writes one row. info must not contain a comma or a newline.
func (l *hz_forensic_log) note(ev string, id, x, y int32, info string) {
	if !l.on.Load() {
		return
	}
	t := hz_mono()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil || !l.on.Load() {
		return
	}
	if l.n > l.max {
		l.on.Store(false)
		fmt.Fprintf(l.w, "%.6f,stop,-1,0,0,size cap reached\n", t)
		l.w.Flush()
		return
	}
	n, _ := fmt.Fprintf(l.w, "%.6f,%s,%d,%d,%d,%s\n", t, ev, id, x, y, info)
	l.n += int64(n)
}
