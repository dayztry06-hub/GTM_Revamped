package main

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"

	"github.com/kenshaw/evdev"
)

func handel_touch_using_direct_touch(index int) touch_control_func {
	fd, err := os.OpenFile(fmt.Sprintf("/dev/input/event%d", index), os.O_RDWR, 0)
	if err != nil {
		logger.Errorf("failed to open device : %v, check whether you have write permission", err)
		os.Exit(3)
	}
	d := evdev.Open(fd)
	go func() {
		<-global_close_signal
		defer d.Close()
	}()

	MTPositionX := d.AbsoluteTypes()[evdev.AbsoluteMTPositionX]
	MTPositionY := d.AbsoluteTypes()[evdev.AbsoluteMTPositionY]
	direct_screen_x := int64(MTPositionX.Max)
	direct_screen_y := int64(MTPositionY.Max)
	logger.Warnf("data will be written straight to the real touchscreen /dev/input/event%d (%d, %d)", index, direct_screen_x, direct_screen_y)
	translateDirectXY := func(x, y int32) (int32, int32) {
		switch global_device_orientation {
		case 0:
			return int32(int64(x) * direct_screen_x / 0x7ffffffe), int32(int64(y) * direct_screen_y / 0x7ffffffe)
		case 1:
			return int32(int64(0x7ffffffe-y) * direct_screen_x / 0x7ffffffe), int32(int64(x) * direct_screen_y / 0x7ffffffe)
		case 2:
			return int32(int64(0x7ffffffe-x) * direct_screen_x / 0x7ffffffe), int32(int64(0x7ffffffe-y) * direct_screen_y / 0x7ffffffe)
		case 3:
			return int32(int64(y) * direct_screen_x / 0x7ffffffe), int32(int64(0x7ffffffe-x) * direct_screen_y / 0x7ffffffe)
		default:
			return int32(int64(x) * direct_screen_x / 0x7ffffffe), int32(int64(y) * direct_screen_y / 0x7ffffffe)
		}
	}
	var count int32 = 0    //BTN_TOUCH is 1 on require (down) and 0 on release (up)
	var last_id int32 = -1 //ABS_MT_SLOT last_id is updated after every action, if it differs an extra MT_SLOT event is sent
	unixFd := int(fd.Fd())
	go func() {
		<-global_close_signal
		fd.Close()
	}()

	require_init := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_SLOT, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TRACKING_ID, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_POSITION_X, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_POSITION_Y, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 4},
		{Type: EV_ABS, Code: ABS_MT_PRESSURE, Value: 1},
		{Type: EV_KEY, Code: BTN_TOUCH, Value: DOWN},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	require := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_SLOT, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TRACKING_ID, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_POSITION_X, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_POSITION_Y, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 4},
		{Type: EV_ABS, Code: ABS_MT_PRESSURE, Value: 1},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	release := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_PRESSURE, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TRACKING_ID, Value: -1},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	switch_release := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_SLOT, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_PRESSURE, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TRACKING_ID, Value: -1},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	release_btnup := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_PRESSURE, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TRACKING_ID, Value: -1},
		{Type: EV_KEY, Code: BTN_TOUCH, Value: UP},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	switch_release_btnup := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_SLOT, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_PRESSURE, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TRACKING_ID, Value: -1},
		{Type: EV_KEY, Code: BTN_TOUCH, Value: UP},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	switch_move := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_SLOT, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_POSITION_X, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_POSITION_Y, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 4},
		{Type: EV_ABS, Code: ABS_MT_PRESSURE, Value: 1},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	move := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_POSITION_X, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_POSITION_Y, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 4},
		{Type: EV_ABS, Code: ABS_MT_PRESSURE, Value: 1},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	return func(control_data touch_control_pack) {
		// logger.Tracef("direct touch handeler recv control data:%v", control_data)
		if control_data.id == -1 { //under normal conditions a control pack with ID=-1 never gets here, so it can be dropped
			return
		}
		switch control_data.action {
		case TouchActionRequire:
			x, y := translateDirectXY(control_data.x, control_data.y)
			last_id = control_data.id
			if count += 1; count == 1 {
				require_init.Events[0].Value = control_data.id
				require_init.Events[1].Value = control_data.id
				require_init.Events[2].Value = x
				require_init.Events[3].Value = y
				unix.Write(unixFd, require_init.data)
			} else {
				require.Events[0].Value = control_data.id
				require.Events[1].Value = control_data.id
				require.Events[2].Value = x
				require.Events[3].Value = y
				unix.Write(unixFd, require.data)
			}

		case TouchActionRelease:
			if last_id != control_data.id {
				last_id = control_data.id
				if count -= 1; count == 0 {
					switch_release_btnup.Events[0].Value = control_data.id
					unix.Write(unixFd, switch_release_btnup.data)
				} else {
					switch_release.Events[0].Value = control_data.id
					unix.Write(unixFd, switch_release.data)
				}
			} else {
				if count -= 1; count == 0 {
					unix.Write(unixFd, release_btnup.data)
				} else {
					unix.Write(unixFd, release.data)
				}
			}
		case TouchActionMove:
			x, y := translateDirectXY(control_data.x, control_data.y)
			if last_id != control_data.id {
				last_id = control_data.id
				switch_move.Events[0].Value = control_data.id
				switch_move.Events[1].Value = x
				switch_move.Events[2].Value = y
				unix.Write(unixFd, switch_move.data)

			} else {
				move.Events[0].Value = x
				move.Events[1].Value = y
				unix.Write(unixFd, move.data)
			}
		}
	}
}
