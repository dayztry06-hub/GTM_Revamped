package main

import (
	"sync/atomic"
	"time"
)

var view_block_until int64

func block_view_for(ms int) {
	if ms <= 0 {
		return
	}
	atomic.StoreInt64(&view_block_until, time.Now().Add(time.Duration(ms)*time.Millisecond).UnixNano())
}

func view_blocked() bool {
	return time.Now().UnixNano() < atomic.LoadInt64(&view_block_until)
}
