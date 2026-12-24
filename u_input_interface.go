package main

import (
	"bytes"
	"encoding/binary"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"os"
	"unsafe"

	"github.com/lunixbochs/struc"
	"golang.org/x/sys/unix"

	"github.com/kenshaw/evdev"
)

func toUInputName(name []byte) [uinputMaxNameSize]byte {
	var fixedSizeName [uinputMaxNameSize]byte
	copy(fixedSizeName[:], name)
	return fixedSizeName
}

func uInputDevToBytes(uiDev UinputUserDev) []byte {
	var buf bytes.Buffer
	_ = struc.PackWithOptions(&buf, &uiDev, &struc.Options{Order: binary.LittleEndian})
	return buf.Bytes()
}

func createDevice(f *os.File) (err error) {
	return ioctl(f.Fd(), UIDEVCREATE(), uintptr(0))
}

func create_u_input_touch_screen() *os.File {
	deviceFile, err := os.OpenFile("/dev/uinput", syscall.O_WRONLY|syscall.O_NONBLOCK, 0660)
	if err != nil {
		logger.Errorf("create u_input touch_screen error:%v", err)
		return nil
	}
	ioctl(deviceFile.Fd(), UISETEVBIT(), evKey)
	ioctl(deviceFile.Fd(), UISETKEYBIT(), 0x014a) //one is BTN_TOUCH, no idea what the other one is
	ioctl(deviceFile.Fd(), UISETKEYBIT(), 0x003e) //copied straight from a phone

	ioctl(deviceFile.Fd(), UISETEVBIT(), evAbs)
	ioctl(deviceFile.Fd(), UISETABSBIT(), absMtSlot)
	ioctl(deviceFile.Fd(), UISETABSBIT(), absMtTrackingId)

	ioctl(deviceFile.Fd(), UISETABSBIT(), absMtTouchMajor)
	ioctl(deviceFile.Fd(), UISETABSBIT(), absMtWidthMajor)
	ioctl(deviceFile.Fd(), UISETABSBIT(), absMtPressure)
	ioctl(deviceFile.Fd(), UISETABSBIT(), absMtToolType)
	ioctl(deviceFile.Fd(), UISETABSBIT(), absMtPositionX)
	ioctl(deviceFile.Fd(), UISETABSBIT(), absMtPositionY)

	ioctl(deviceFile.Fd(), UISETPROPBIT(), inputPropDirect)

	var absMin [absCnt]int32
	absMin[absMtPositionX] = 0
	absMin[absMtPositionY] = 0
	absMin[absMtTouchMajor] = 0
	absMin[absMtWidthMajor] = 0
	absMin[absMtPressure] = 0
	absMin[absMtToolType] = 0
	absMin[absMtSlot] = 0
	absMin[absMtTrackingId] = 0

	var absMax [absCnt]int32
	// absMax[absMtPositionX] = width << touch_pos_scale  //scaling gives higher precision
	// absMax[absMtPositionY] = height << touch_pos_scale //the coordinate system scales around the origin automatically

	absMax[absMtPositionX] = 0x7ffffffe
	absMax[absMtPositionY] = 0x7ffffffe

	absMax[absMtTouchMajor] = 255 // standard driver max; 28 was only the largest value seen in the capture. Android size = raw/255
	absMax[absMtWidthMajor] = 0
	absMax[absMtPressure] = 1 // binary like the reference panel: raw 1 while down is MotionEvent pressure 1.0
	absMax[absMtToolType] = 2   // evdev MT_TOOL_FINGER=0, MT_TOOL_PEN=1, MT_TOOL_PALM=2
	absMax[absMtSlot] = 9
	absMax[absMtTrackingId] = 65535

	uiDev := UinputUserDev{
		Name: toUInputName([]byte("fts")),
		ID: InputID{
			BusType: 0,
			Vendor:  randUInt16Num(0x2000),
			Product: randUInt16Num(0x2000),
			Version: randUInt16Num(0x20),
		},
		EffectsMax: 0,
		AbsMax:     absMax,
		AbsMin:     absMin,
		AbsFuzz:    [absCnt]int32{},
		AbsFlat:    [absCnt]int32{},
	}
	deviceFile.Write(uInputDevToBytes(uiDev))
	createDevice(deviceFile)
	return deviceFile
}

// func create_u_input_touch_screen(index int) *os.File {
// 	fd, err := os.OpenFile(fmt.Sprintf("/dev/input/event%d", index), os.O_RDONLY, 0)
// 	if err != nil {
// 		logger.Errorf("failed to read device : %v", err)
// 		return nil
// 	}
// 	d := evdev.Open(fd)
// 	defer d.Close()

// 	deviceFile, err := os.OpenFile("/dev/uinput", syscall.O_WRONLY|syscall.O_NONBLOCK, 0660)
// 	if err != nil {
// 		logger.Errorf("create u_input touch_screen error:%v", err)
// 		return nil
// 	}

// 	ioctl(deviceFile.Fd(), UISETEVBIT(), evKey)
// 	for key := range d.KeyTypes() {
// 		ioctl(deviceFile.Fd(), UISETKEYBIT(), uintptr(key)) //one is BTN_TOUCH, no idea what the other one is
// 	}

// 	ioctl(deviceFile.Fd(), UISETEVBIT(), evAbs)
// 	var initAbsVal [absCnt]int32
// 	var initAbsMin [absCnt]int32
// 	var initAbsMax [absCnt]int32
// 	var initAbsFuzz [absCnt]int32
// 	var initAbsFlat [absCnt]int32
// 	var initAbsRes [absCnt]int32

// 	for key, value := range d.AbsoluteTypes() {
// 		ioctl(deviceFile.Fd(), UISETABSBIT(), uintptr(key))
// 		initAbsVal[key] = value.Val
// 		initAbsMin[key] = value.Min
// 		initAbsMax[key] = value.Max
// 		initAbsFuzz[key] = value.Fuzz
// 		initAbsFlat[key] = value.Flat
// 		initAbsRes[key] = value.Res
// 	}

// 	ioctl(deviceFile.Fd(), UISETPROPBIT(), inputPropDirect)

// 	uiDev := UinputUserDev{
// 		Name: toUInputName([]byte("v_touch_screen_KKK")),
// 		ID: InputID{
// 			BusType: 0,
// 			Vendor:  randUInt16Num(0x2000),
// 			Product: randUInt16Num(0x2000),
// 			Version: randUInt16Num(0x20),
// 		},
// 		EffectsMax: 0,
// 		AbsMax:     initAbsMax,
// 		AbsMin:     initAbsMin,
// 		AbsFuzz:    initAbsFlat,
// 		AbsFlat:    initAbsFlat,
// 	}
// 	deviceFile.Write(uInputDevToBytes(uiDev))
// 	createDevice(deviceFile)
// 	return deviceFile
// }

func create_u_input_mouse_keyboard() *os.File {
	deviceFile, err := os.OpenFile("/dev/uinput", syscall.O_WRONLY|syscall.O_NONBLOCK, 0660)
	if err != nil {
		logger.Errorf("create u_input mouse error:%v", err)
		return nil
	}
	ioctl(deviceFile.Fd(), UISETEVBIT(), evSyn)
	ioctl(deviceFile.Fd(), UISETEVBIT(), evKey)
	ioctl(deviceFile.Fd(), UISETEVBIT(), evRel)
	ioctl(deviceFile.Fd(), UISETEVRELBIT(), relX)
	ioctl(deviceFile.Fd(), UISETEVRELBIT(), relY)
	ioctl(deviceFile.Fd(), UISETEVRELBIT(), relWheel)
	ioctl(deviceFile.Fd(), UISETEVRELBIT(), relHWheel)
	for i := 0x110; i < 0x117; i++ {
		ioctl(deviceFile.Fd(), UISETKEYBIT(), uintptr(i))
	}
	for i := 0; i < 256; i++ {
		ioctl(deviceFile.Fd(), UISETKEYBIT(), uintptr(i))
	}

	uiDev := UinputUserDev{
		Name: toUInputName([]byte(uinput_keyboard_mouse_dev_name)),
		ID: InputID{
			BusType: 0,
			Vendor:  randUInt16Num(0x2000),
			Product: randUInt16Num(0x2000),
			Version: randUInt16Num(0x20),
		},
		EffectsMax: 0,
		AbsMax:     [absCnt]int32{},
		AbsMin:     [absCnt]int32{},
		AbsFuzz:    [absCnt]int32{},
		AbsFlat:    [absCnt]int32{},
	}
	deviceFile.Write(uInputDevToBytes(uiDev))
	createDevice(deviceFile)
	return deviceFile
}

func handel_u_input_mouse_keyboard(u_input chan *u_input_control_pack) {
	sizeofEvent := int(unsafe.Sizeof(evdev.Event{}))
	sendEvents := func(fd *os.File, events []*evdev.Event) {
		if fd == nil {
			logger.Warnf("fd is nil,pass %v", events)
			return
		}

		buf := make([]byte, sizeofEvent*len(events))
		for i, event := range events {
			copy(buf[i*sizeofEvent:], (*(*[1<<27 - 1]byte)(unsafe.Pointer(event)))[:sizeofEvent])
		}
		n, err := fd.Write(buf)
		if err != nil {
			logger.Errorf("write %v bytes error:%v", n, err)
		}
	}
	ev_sync := evdev.Event{Type: EV_SYN, Code: 0, Value: 0}
	fd := create_u_input_mouse_keyboard()
	for {
		write_events := make([]*evdev.Event, 0)
		select {
		case <-global_close_signal:
			return
		case pack := <-u_input:
			switch pack.action {
			case UInput_mouse_move:
				write_events = append(write_events, &evdev.Event{Type: EV_REL, Code: REL_X, Value: pack.arg1})
				write_events = append(write_events, &evdev.Event{Type: EV_REL, Code: REL_Y, Value: pack.arg2})
				write_events = append(write_events, &ev_sync)
				sendEvents(fd, write_events)
			case UInput_mouse_btn:
				write_events = append(write_events, &evdev.Event{Type: EV_KEY, Code: uint16(pack.arg1), Value: pack.arg2})
				write_events = append(write_events, &ev_sync)
				sendEvents(fd, write_events)
			case UInput_mouse_wheel:
				write_events = append(write_events, &evdev.Event{Type: EV_REL, Code: uint16(pack.arg1), Value: pack.arg2})
				write_events = append(write_events, &ev_sync)
				sendEvents(fd, write_events)
			case UInput_key_event:
				write_events = append(write_events, &evdev.Event{Type: EV_KEY, Code: uint16(pack.arg1), Value: pack.arg2})
				write_events = append(write_events, &ev_sync)
				sendEvents(fd, write_events)
			}
		}
	}
}

const (
	ABS_MT_POSITION_X  = 0x35
	ABS_MT_POSITION_Y  = 0x36
	ABS_MT_TOUCH_MAJOR = 0x30
	ABS_MT_PRESSURE    = 0x3a
	ABS_MT_TOOL_TYPE   = 0x37
	MT_TOOL_FINGER     = 0 // evdev value. Android's TOOL_TYPE_FINGER (=1) is a different enum.
	ABS_MT_SLOT        = 0x2F
	ABS_MT_TRACKING_ID = 0x39
	SYN_MT_REPORT      = 0x02
	EV_SYN             = 0x00
	EV_KEY             = 0x01
	EV_REL             = 0x02
	EV_ABS             = 0x03
	REL_X              = 0x00
	REL_Y              = 0x01
	REL_WHEEL          = 0x08
	REL_HWHEEL         = 0x06
	SYN_REPORT         = 0x00
	BTN_TOUCH          = 0x14A
)

func get_wm_size() (int32, int32) {
	cmd := exec.Command("sh", "-c", "wm size")
	out, err := cmd.Output()
	if err != nil {
		logger.Errorf("get wm size error:%v", err)
		os.Exit(4)
	}
	wxh := strings.TrimSpace(strings.Split(strings.ReplaceAll(string(out), "\n", " "), " ")[2])
	res := strings.Split(wxh, "x")
	width, _ := strconv.Atoi(res[0])
	height, _ := strconv.Atoi(res[1])
	return int32(width), int32(height)
}

type EventMap struct {
	data   []byte
	Events []evdev.Event
}

func getEventsMMap(events []evdev.Event) EventMap {
	if len(events) == 0 {
		return EventMap{}
	}
	eventPtr := unsafe.Pointer(&events[0])
	sizeofEvent := int(unsafe.Sizeof(events[0]))
	byteSlice := unsafe.Slice((*byte)(eventPtr), len(events)*sizeofEvent)
	// 3. reuse the original slice header to avoid another runtime allocation
	return EventMap{
		data:   byteSlice, // []byte view
		Events: events,    // []Event view
	}
}

func handel_touch_using_uinput_touch() touch_control_func {
	var count int32 = 0    //BTN_TOUCH is 1 on require (down) and 0 on release (up)
	var last_id int32 = -1 //ABS_MT_SLOT last_id is updated after every action, if it differs an extra MT_SLOT event is sent
	logger.Info("virtual touchscreen created ( 0x7ffffffe x 0x7ffffffe )")
	fd := create_u_input_touch_screen()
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
		{Type: EV_ABS, Code: ABS_MT_TOOL_TYPE, Value: MT_TOOL_FINGER},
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
		{Type: EV_ABS, Code: ABS_MT_TOOL_TYPE, Value: MT_TOOL_FINGER},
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
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	move := getEventsMMap([]evdev.Event{
		{Type: EV_ABS, Code: ABS_MT_POSITION_X, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_POSITION_Y, Value: 0},
		{Type: EV_ABS, Code: ABS_MT_TOUCH_MAJOR, Value: 4},
		{Type: EV_SYN, Code: 0, Value: 0},
	})

	return func(control_data touch_control_pack) {
		// logger.Tracef("direct touch handeler recv control data:%v", control_data)
		if control_data.id == -1 { //under normal conditions a control pack with ID=-1 never gets here, so it can be dropped
			return
		}
		switch control_data.action {
		case TouchActionRequire:
			x, y := rotateAbsoluteXY(control_data.x, control_data.y)
			last_id = control_data.id
			major := hz_resolve_attrs(control_data, true)
			hz_note_major(control_data.id, major)
			hz_fx.note("mj", control_data.id, major, 0, "dn")
			require_init.Events[4].Value = major
			require.Events[4].Value = major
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
			x, y := rotateAbsoluteXY(control_data.x, control_data.y)
			major := hz_resolve_attrs(control_data, false)
			hz_note_major(control_data.id, major)
			hz_fx.note("mj", control_data.id, major, 0, "mv")
			if last_id != control_data.id {
				last_id = control_data.id
				switch_move.Events[0].Value = control_data.id
				switch_move.Events[1].Value = x
				switch_move.Events[2].Value = y
				switch_move.Events[3].Value = major
				unix.Write(unixFd, switch_move.data)

			} else {
				move.Events[0].Value = x
				move.Events[1].Value = y
				move.Events[2].Value = major
				unix.Write(unixFd, move.data)
			}
		}
	}
}
