package main

import (
	"bufio"
	"context"
	"embed"
	"encoding/binary"
	"fmt"
	"io/ioutil"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/akamensky/argparse"
	"github.com/kenshaw/evdev"
	"go.bug.st/serial"
)

var go_build_version string = ""
var uinput_keyboard_mouse_dev_name = ""

type event_pack struct {
	//one action, made of a series of events
	dev_name string
	dev_type dev_type
	events   []*evdev.Event
}

type touch_control_pack struct {
	//touch control info
	action   int8
	id       int32
	x        int32
	y        int32
	screen_x int32
	screen_y int32
	major    int32 //0 = unset, writer picks the value
}

type u_input_control_pack struct {
	action int8
	arg1   int32
	arg2   int32
}

type touch_control_func func(data touch_control_pack)

var global_motion_sensors_range = make(map[string]map[uint16][]int32) //global sensor range parameters { dev_name: { x:[-100,100] , y:[-200,200]  } }

func dev_reader(event_reader chan *event_pack, index int) {
	fd, err := os.OpenFile(fmt.Sprintf("/dev/input/event%d", index), os.O_RDONLY, 0)
	if err != nil {
		logger.Errorf("failed to read device : %v", err)
		return
	}
	d := evdev.Open(fd)
	defer d.Close()
	event_ch := d.Poll(context.Background())
	events := make([]*evdev.Event, 0)
	dev_name := d.Name()
	dev_type := check_dev_type(d, fd)

	if dev_type == type_motion_sensors {
		global_motion_sensors_range[dev_name] = map[uint16][]int32{}
		for k, v := range d.AbsoluteTypes() {
			global_motion_sensors_range[dev_name][uint16(k)] = []int32{v.Min, v.Max}
		}
		defer delete(global_motion_sensors_range, dev_name)
	}
	logger.Infof("reading device : %s", dev_name)
	d.Lock()
	defer d.Unlock()
	for {
		select {
		case <-global_close_signal:
			logger.Infof("released device : %s", dev_name)
			return
		case event := <-event_ch:
			if event == nil {
				logger.Warnf("removed device : %s", dev_name)
				return
			} else if event.Type == evdev.SyncReport {
				pack := &event_pack{
					dev_name: dev_name,
					dev_type: dev_type,
					events:   events,
				}
				event_reader <- pack
				events = make([]*evdev.Event, 0)
			} else {
				events = append(events, &event.Event)
			}
		}
	}
}

func touch_dev_reader(event_reader chan *event_pack, index int) {
	fd, err := os.OpenFile(fmt.Sprintf("/dev/input/event%d", index), os.O_RDONLY, 0)
	if err != nil {
		logger.Errorf("failed to read device : %v", err)
		return
	}
	d := evdev.Open(fd)
	defer d.Close()
	event_ch := d.Poll(context.Background())
	events := make([]*evdev.Event, 0)
	dev_name := d.Name()
	abs_max_x := d.AbsoluteTypes()[evdev.AbsoluteMTPositionX].Max
	abs_max_y := d.AbsoluteTypes()[evdev.AbsoluteMTPositionY].Max

	logger.Infof("reading device : %s", dev_name)
	d.Lock()
	defer d.Unlock()
	for {
		select {
		case <-global_close_signal:
			logger.Infof("released device : %s", dev_name)
			return
		case event := <-event_ch:
			if event == nil {
				logger.Warnf("removed device : %s", dev_name)
				return
			} else if event.Type == evdev.SyncReport {
				pack := &event_pack{
					dev_name: dev_name,
					dev_type: type_touch_screen,
					events:   events,
				}
				event_reader <- pack
				events = make([]*evdev.Event, 0)
			} else {
				if event.Event.Code == absMtPositionX {
					event.Event.Value = int32(int64(event.Event.Value) * 0x7ffffffe / int64(abs_max_x))
				}
				if event.Event.Code == absMtPositionY {
					event.Event.Value = int32(int64(event.Event.Value) * 0x7ffffffe / int64(abs_max_y))
				}
				events = append(events, &event.Event)
			}
		}
	}
}

func udp_event_injector(ch chan *event_pack, port int) {
	time.Sleep(time.Duration(200) * time.Millisecond)
	conn, err := CreateUDPReader(fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		logger.Errorf("ERROR:%v", err)
		return
	}
	recv_ch := conn.ReadChan()
	logger.Infof("ready to receive remote events from these addresses: ")
	interfaces, err := net.Interfaces()
	if err != nil {
		panic(err)
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ipv4 := ipNet.IP.To4()
			if ipv4 == nil {
				continue // skip non IPv4 addresses
			}
			if !ipv4.IsLoopback() {
				logger.Infof("UDP://%s:%v", ipv4, port)
			}
		}
	}
	for {
		select {
		case <-global_close_signal:
			return
		case pack := <-recv_ch: //packet format: <event_count:1byte><event1:8byte><event2:8byte>...<eventN:8byte><dev_type:1byte><dev_name:N byte>
			event_count := int(pack[0])
			events := make([]*evdev.Event, 0)
			for i := 0; i < event_count; i++ {
				event := &evdev.Event{
					Type:  evdev.EventType(uint16(binary.LittleEndian.Uint16(pack[8*i+1 : 8*i+3]))),
					Code:  uint16(binary.LittleEndian.Uint16(pack[8*i+3 : 8*i+5])),
					Value: int32(binary.LittleEndian.Uint32(pack[8*i+5 : 8*i+9])),
				}
				events = append(events, event)
			}
			e_pack := &event_pack{
				dev_name: string(pack[event_count*8+2:]),
				dev_type: dev_type(pack[event_count*8+1]),
				events:   events,
			}
			ch <- e_pack
		}
	}
}

func uds_event_injector(ch chan *event_pack, address string) {
	time.Sleep(time.Duration(200) * time.Millisecond)
	conn, err := CreateUDSReader(address)
	if err != nil {
		logger.Errorf("ERROR:%v", err)
		return
	}
	recv_ch := conn.ReadChan()
	logger.Infof("ready to receive remote events from UDS:[%s]", address)
	for {
		select {
		case <-global_close_signal:
			return
		case pack := <-recv_ch: //packet format: <event_count:1byte><event1:8byte><event2:8byte>...<eventN:8byte><dev_type:1byte><dev_name:N byte>
			event_count := int(pack[0])
			events := make([]*evdev.Event, 0)
			for i := 0; i < event_count; i++ {
				event := &evdev.Event{
					Type:  evdev.EventType(uint16(binary.LittleEndian.Uint16(pack[8*i+1 : 8*i+3]))),
					Code:  uint16(binary.LittleEndian.Uint16(pack[8*i+3 : 8*i+5])),
					Value: int32(binary.LittleEndian.Uint32(pack[8*i+5 : 8*i+9])),
				}
				events = append(events, event)
			}
			e_pack := &event_pack{
				dev_name: string(pack[event_count*8+2:]),
				dev_type: dev_type(pack[event_count*8+1]),
				events:   events,
			}
			ch <- e_pack
		}
	}
}

var global_close_signal = make(chan bool)  //only closed when the program exits, not used for anything else
var global_is_wordking_remote bool = false // whether we are being remote controlled and cannot read the touchscreen state
var global_device_orientation int32 = 0
var global_screen_x int32 = 1000
var global_screen_y int32 = 1000
var global_external_screen_x int32 = 1000
var global_external_screen_y int32 = 1000
var global_external_screen_scale_enabled = false
var global_external_screen_scale_func func(x, y int32) (int32, int32)

func get_device_orientation() int32 {
	output, err := exec.Command("sh", "-c", "dumpsys input").Output()
	if err != nil {
		return 0
	}
	re := regexp.MustCompile(`orientation=(\d+)`)
	matches := re.FindStringSubmatch(string(output))
	if len(matches) > 1 {
		orientation := matches[1]
		result, err := strconv.Atoi(string(orientation))
		if err != nil {
			return 0
		} else {
			return int32(result)
		}
	} else {
		return 0
	}
}

func listen_device_orientation() {
	for {
		select {
		case <-global_close_signal:
			return
		default:
			var now_orientation int32 = get_device_orientation()
			if global_device_orientation != now_orientation {
				global_device_orientation = now_orientation
				logger.Debugf("device orientation changed\t[%d]", now_orientation)
			}
			time.Sleep(time.Duration(1) * time.Second)
		}
	}
}

type dev_type uint8

const (
	type_mouse          = dev_type(0)
	type_keyboard       = dev_type(1)
	type_joystick       = dev_type(2)
	type_touch_screen   = dev_type(3)
	type_touch_pad      = dev_type(4)
	type_motion_sensors = dev_type(5)
	type_unknown        = dev_type(6)
)

const (
	_INPUT_PROP_POINTER = 0 // bit number
	_INPUT_PROP_DIRECT  = 1
)

func check_dev_type(dev *evdev.Evdev, fd *os.File) dev_type {
	abs := dev.AbsoluteTypes()
	key := dev.KeyTypes()
	rel := dev.RelativeTypes()
	_, MTPositionX := abs[evdev.AbsoluteMTPositionX]
	_, MTPositionY := abs[evdev.AbsoluteMTPositionY]
	_, MTSlot := abs[evdev.AbsoluteMTSlot]
	_, MTTrackingID := abs[evdev.AbsoluteMTTrackingID]
	if MTPositionX && MTPositionY && MTSlot && MTTrackingID {
		var bits int32
		ioctl(fd.Fd(), EVIOCGPROP(), uintptr(unsafe.Pointer(&bits)))
		if bits&(1<<_INPUT_PROP_DIRECT) != 0 {
			return type_touch_screen
		}
		if bits&(1<<_INPUT_PROP_POINTER) != 0 {
			return type_touch_pad
		}
		return type_unknown
		// return type_touch_screen //these abs types are enough to detect a touchscreen
	}
	_, RelX := rel[evdev.RelativeX]
	_, RelY := rel[evdev.RelativeY]
	_, Wheel := rel[evdev.RelativeWheel]
	_, MouseLeft := key[evdev.BtnLeft]
	_, MouseRight := key[evdev.BtnRight]
	if RelX && RelY && Wheel && MouseLeft && MouseRight {
		return type_mouse //mouse: detect XY, wheel and left/right keys
	}
	keyboard_keys := true
	for i := evdev.KeyEscape; i <= evdev.KeyScrollLock; i++ {
		_, ok := key[i]
		keyboard_keys = keyboard_keys && ok
	}
	if keyboard_keys {
		return type_keyboard //keyboard: detect keycode(1-70)
	}

	axis_count := len(abs)
	btn_count := len(key)
	if axis_count >= 4 { //check whether the number of axes means two sticks, may give false positives
		if btn_count == 0 { //more than 4 axes and no keys is taken for a motion sensor
			return type_motion_sensors
		} else if btn_count > 8 {
			return type_joystick //more than 8 keys
		}
	}
	return type_unknown
}

type byEventNum []os.FileInfo

func (s byEventNum) Len() int      { return len(s) }
func (s byEventNum) Swap(i, j int) { s[i], s[j] = s[j], s[i] }
func (s byEventNum) Less(i, j int) bool {
	// keep the digits only
	numI := mustNum(s[i].Name())
	numJ := mustNum(s[j].Name())
	return numI < numJ
}

func mustNum(name string) int {
	base := strings.TrimPrefix(name, "event")
	n, _ := strconv.Atoi(base)
	return n
}

func get_possible_device_indexes(skipList map[int]bool) map[int]dev_type {
	files, _ := ioutil.ReadDir("/dev/input")
	var events []os.FileInfo
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "event") {
			events = append(events, f)
		}
	}

	sort.Sort(byEventNum(events))
	result := make(map[int]dev_type)
	for _, file := range events {
		if file.IsDir() {
			continue
		}
		if len(file.Name()) <= 5 {
			continue
		}
		if file.Name()[:5] != "event" {
			continue
		}
		index, _ := strconv.Atoi(file.Name()[5:])
		reading, exist := skipList[index]
		if exist && reading {
			continue
		} else {
			fd, err := os.OpenFile(fmt.Sprintf("/dev/input/%s", file.Name()), os.O_RDONLY, 0)
			if err != nil {
				logger.Errorf("failed to read device /dev/input/%s : %v ", file.Name(), err)
			}
			d := evdev.Open(fd)
			defer d.Close()
			devType := check_dev_type(d, fd)
			if devType != type_unknown {
				result[index] = devType
			}
		}
	}
	return result
}

func get_dev_name_by_index(index int) string {
	fd, err := os.OpenFile(fmt.Sprintf("/dev/input/event%d", index), os.O_RDONLY, 0)
	if err != nil {
		return "failed to read device name"
	}
	d := evdev.Open(fd)
	defer d.Close()
	return d.Name()
}

func execute_view_move(handelerInstance *TouchHandler, x, stepValue, sleepMS int) {
	handelerInstance.handel_view_move(0, 0)
	time.Sleep(time.Millisecond * time.Duration(sleepMS))
	if x > 0 {
		steps := x / stepValue
		for i := 0; i < steps; i++ {
			if !handelerInstance.map_on {
				break
			}
			handelerInstance.handel_view_move(int32(stepValue), 0)
			time.Sleep(time.Millisecond * time.Duration(sleepMS))
		}
		handelerInstance.handel_view_move(int32(x%stepValue), 0)
	} else {
		steps := -x / stepValue
		for i := 0; i < steps; i++ {
			if !handelerInstance.map_on {
				break
			}
			handelerInstance.handel_view_move(-int32(stepValue), 0)
			time.Sleep(time.Millisecond * time.Duration(sleepMS))
		}
		handelerInstance.handel_view_move(-int32(x%stepValue), 0)
	}
}

func stdin_control_view_move(handelerInstance *TouchHandler) {
	logger.Info("enter a value to control view movement precisely [ x | x step interval ]")
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		args := strings.Split(scanner.Text(), " ")
		var x, stepValue, sleepMS int
		var err error
		if len(args) == 1 {
			x, err = strconv.Atoi(args[0])
			if err != nil {
				logger.Errorf("input error: %s", err)
				continue
			} else {
				stepValue = 24
				sleepMS = 16
			}

		} else if len(args) == 3 {
			x, err = strconv.Atoi(args[0])
			if err != nil {
				logger.Errorf("input error: %s", err)
				continue
			}
			stepValue, err = strconv.Atoi(args[1])
			if err != nil {
				logger.Errorf("input error: %s", err)
				continue
			}
			sleepMS, err = strconv.Atoi(args[2])
			if err != nil {
				logger.Errorf("input error: %s", err)
				continue
			}
		} else {
			logger.Error("bad arguments usage:x | x stepValue sleepMS")
			continue
		}
		logger.Infof("x: %d stepValue: %d sleepMS: %d", x, stepValue, sleepMS)
		if handelerInstance.map_on {
			execute_view_move(handelerInstance, x, stepValue, sleepMS)
		} else {
			logger.Info("waiting for the mapping switch to turn on...")
			for {
				if !handelerInstance.map_on {
					time.Sleep(time.Duration(100) * time.Millisecond)
				} else {
					execute_view_move(handelerInstance, x, stepValue, sleepMS)
					break
				}
			}
		}
	}
}

func get_MT_size(indexes map[int]bool) (int32, int32) { //get the max of MTPositionX and MTPositionY
	//on the 1+7p this equals get_wm_size
	//but the RedMagic 7s Pro seems to use scaling for more precision, the actual value is rawValue >> 3
	// rawValue * wm_size / mt_size = true_value
	for index, _ := range indexes {
		fd, err := os.OpenFile(fmt.Sprintf("/dev/input/event%d", index), os.O_RDONLY, 0)
		if err != nil {
			logger.Errorf("get_MT_size error:%v", err)
		}
		d := evdev.Open(fd)
		defer d.Close()
		abs := d.AbsoluteTypes()
		MTPositionX, _ := abs[evdev.AbsoluteMTPositionX]
		MTPositionY, _ := abs[evdev.AbsoluteMTPositionY]
		return MTPositionX.Max, MTPositionY.Max
	}
	return int32(1), int32(1)
}

func OpenSerialWritePipe(portName string, baudRate int) (serial.Port, error) {
	mode := &serial.Mode{
		BaudRate: baudRate,
	}
	port, err := serial.Open(portName, mode)
	if err != nil {
		return nil, err
	}
	return port, nil
}

func auto_detect_and_read(event_chan chan *event_pack, patern string) {
	//detect devices automatically and read them, loops the detection, manages device insert and removal
	devices := make(map[int]bool)
	for {
		select {
		case <-global_close_signal:
			return
		default:
			auto_detect_result := get_possible_device_indexes(devices)
			devTypeFriendlyName := map[dev_type]string{
				type_mouse:          "mouse",
				type_keyboard:       "keyboard",
				type_joystick:       "gamepad",
				type_touch_screen:   "touchscreen",
				type_touch_pad:      "touchpad",
				type_motion_sensors: "motion sensor",
				type_unknown:        "unknown",
			}
			for index, devType := range auto_detect_result {
				devName := get_dev_name_by_index(index)
				if devName == uinput_keyboard_mouse_dev_name {
					continue //skip generated virtual devices
				}
				re := regexp.MustCompile(patern)
				if !re.MatchString(devName) {
					// logger.Debugf("device name %s does not match %s", devName, patern)
					continue
				}
				if devType == type_mouse || devType == type_keyboard || devType == type_joystick || devType == type_motion_sensors {
					logger.Debugf("detected device %s(/dev/input/event%d) : %s", devName, index, devTypeFriendlyName[devType])
					localIndex := index
					go func() {
						devices[localIndex] = true
						dev_reader(event_chan, localIndex)
						devices[localIndex] = false
					}()
				}
			}
			time.Sleep(time.Duration(500) * time.Millisecond)
		}
	}
}

func parseSenderAddress(s string, defaultPort int) (string, int, error) {
	parts := strings.Split(s, ":")
	if len(parts) == 1 {
		ip := parts[0]
		return ip, defaultPort, nil
	}
	if len(parts) == 2 {
		ip := parts[0]
		port, err := strconv.Atoi(parts[1])
		if err != nil {
			return "", 0, fmt.Errorf("invalid port value: %v", err)
		}
		return ip, port, nil
	}
	return "", 0, fmt.Errorf("invalid address format: expected 'IP' or 'IP:PORT', got %s", s)
}

func fileExists(filename string) bool {
	_, err := os.Stat(filename)
	return !os.IsNotExist(err)
}

//go:embed configs
var configs embed.FS

func main() {

	parser := argparse.NewParser("go-touch-mapper", " ")

	var configPath *string = parser.String("c", "config", &argparse.Options{
		Required: false,
		Help:     "config file path, a default template is used to create it if it does not exist",
	})

	var create_js_info *bool = parser.Flag("", "create-js-info", &argparse.Options{
		Required: false,
		Default:  false,
		Help:     "create gamepad config file mode",
	})

	var patern *string = parser.String("", "pattern", &argparse.Options{
		Required: false,
		Default:  ".*",
		Help:     "regex used to filter device names",
	})

	var as_remote_control *string = parser.String("s", "sender", &argparse.Options{
		Required: false,
		Default:  "",
		Help:     "send local events to a remote host, enter IP:PORT e.g. 192.168.3.7:61069 or only the IP to use the default port 61069",
	})

	var control_mode *string = parser.String("m", "mode", &argparse.Options{
		Required: false,
		Default:  "uinput",
		Help:     "touch scheme, available control modes:    \tuinput:\t\tcreate a virtual touchscreen with uinput  \tinputmanager:\tcontrol the Android inputManager over UDS \thid:\t\tcontrol a microcontroller emulating a USB touchscreen over serial  \totg:\t\temulate a USB touchscreen with Linux USB gadget on this device, device file is /dev/hidg0 \tdirect:\t\twrite straight to the real touchscreen, needs root or an old Android version",
	})

	var mixTouchDisabled *bool = parser.Flag("t", "disable-mix", &argparse.Options{
		Required: false,
		Help:     "turn touch mixing off, only takes effect in uinput and inputmanager mode",
		Default:  false,
	})

	var inputTouchEventIndex *int = parser.Int("i", "input-touch-index", &argparse.Options{
		Required: false,
		Default:  -1,
		Help:     "real touchscreen device index, selects the real touchscreen in direct mode and touch mixing mode, default -1 means not set",
	})

	var uinputMouseKeyboardDisabled *bool = parser.Flag("u", "disable-uinput", &argparse.Options{
		Required: false,
		Help:     "do not create the uinput mouse and keyboard devices, only takes effect in uinput, inputmanager and direct mode",
		Default:  false,
	})

	var usingInputManagerDisplayID *int = parser.Int("", "display-id", &argparse.Options{
		Required: false,
		Default:  0,
		Help:     "display ID, only for inputmanager mode, lets you control an extra display when there are several",
	})

	var usingHIDTouchTtyPath *string = parser.String("", "tty-path", &argparse.Options{
		Required: false,
		Default:  "",
		Help:     "serial device path, required in hid mode",
	})

	var usingDeviceRotation *int = parser.Int("", "rotation", &argparse.Options{
		Required: false,
		Default:  1,
		Help:     "set the screen orientation by hand, only needed in hid and otg mode (-v is recommended)",
	})

	var using_remote_control *bool = parser.Flag("r", "remote-control", &argparse.Options{
		Required: false,
		Default:  false,
		Help:     "whether to receive remote events over UDP/uds",
	})

	var port *int = parser.Int("p", "port", &argparse.Options{
		Required: false,
		Help:     "UDP port that listens for remote events and the control panel port",
		Default:  61069,
	})

	var uds_address *string = parser.String("", "uds", &argparse.Options{
		Required: false,
		Default:  "@uds_mouse_keyboard_event_socket",
		Help:     "uds address to listen on, default @uds_mouse_keyboard_event_socket",
	})

	var using_v_mouse *bool = parser.Flag("v", "v-mouse", &argparse.Options{
		Required: false,
		Default:  false,
		Help:     "simulate a mouse with touch, needs the external cursor display program vPointer, can also be used to get the screen orientation in hid and otg mode",
	})

	var using_remote_v_mouse *string = parser.String("", "v-mouse-addr", &argparse.Options{
		Required: false,
		Default:  "",
		Help:     "address of the simulated cursor display program, default is port 6533 on this device, enter IP:PORT e.g. 192.168.3.7:6533 or only the IP to use the default port 6533",
	})

	var external_screen *string = parser.String("e", "external-screen", &argparse.Options{
		Required: false,
		Default:  "",
		Help:     "external screen resolution, format: WxH e.g. 3440x1440, used for coordinate scaling in hid and otg mode",
	})

	var view_release_timeout *int = parser.Int("", "auto-release", &argparse.Options{
		Required: false,
		Help:     "stillness in ms that triggers the view auto release, checked in 50ms units, 0 disables it",
		Default:  200,
	})

	var measure_sensitivity_mode *bool = parser.Flag("", "measure-mode", &argparse.Options{
		Required: false,
		Default:  false,
		Help:     "show the view movement pixel count, accepts a value to simulate a swipe, arrow keys fine tune it, used to test sensitivity",
	})

	var debug_mode *bool = parser.Flag("d", "debug-mode", &argparse.Options{
		Required: false,
		Default:  false,
		Help:     "print debug info",
	})

	err := parser.Parse(os.Args)
	if err != nil {
		fmt.Print(parser.Usage(err))
		os.Exit(1)
	}

	if go_build_version == "" {
		go_build_version = "DEV"
	}
	uinput_keyboard_mouse_dev_name = fmt.Sprintf("EVO80_Keyboard_%s", go_build_version)
	logger.Infof("current build version: %v", go_build_version)

	// parse the external screen parameters
	if *external_screen != "" {
		parts := strings.Split(*external_screen, "x")
		if len(parts) != 2 {
			logger.Errorf("bad external screen parameter format, should be WxH e.g. 3440x1440")
			os.Exit(1)
		}
		w, err := strconv.Atoi(parts[0])
		if err != nil || w <= 0 {
			logger.Errorf("bad external screen width parameter: %s", parts[0])
			os.Exit(1)
		}
		h, err := strconv.Atoi(parts[1])
		if err != nil || h <= 0 {
			logger.Errorf("bad external screen height parameter: %s", parts[1])
			os.Exit(1)
		}
		global_external_screen_x = int32(w)
		global_external_screen_y = int32(h)
		global_external_screen_scale_enabled = true
		logger.Infof("external screen mode enabled: %dx%d", w, h)
	}

	if *debug_mode {
		logger.WithDebug()
		logger.Debug("debug on")
	}
	//=====================================================================================================================================
	if *create_js_info {
		//=================================================================================================================================
		// create gamepad config file part
		auto_detect_result := get_possible_device_indexes(make(map[int]bool))
		js_events := make([]int, 0)
		for index, devType := range auto_detect_result {
			if devType == type_joystick {
				js_events = append(js_events, index)
			}
		}
		if len(js_events) == 1 {
			create_js_info_file(js_events[0])
		} else {
			if len(js_events) == 0 {
				logger.Error("no gamepad detected")
			} else {
				logger.Infof("several gamepads detected")
				for index, EventIndex := range js_events {
					devName := get_dev_name_by_index(EventIndex)
					logger.Infof("[%d] %s (/dev/input/event%d)", index, devName, EventIndex)
				}
				logger.Infof("enter the index of the gamepad to create a config file for")
				var js_index int
				fmt.Scanln(&js_index)
				if js_index < 0 || js_index >= len(js_events) {
					logger.Errorf("entered gamepad index %d is invalid", js_index)
					return
				}
				create_js_info_file(js_events[js_index])
			}
		}
		return
		//=================================================================================================================================
	} else if *as_remote_control != "" {
		//=================================================================================================================================
		// remote event sender part
		ip, port, err := parseSenderAddress(*as_remote_control, 61069)
		if err != nil {
			logger.Errorf("failed to parse the send address: %v", err)
			return
		}
		logger.Infof("starting the remote event sender, target address %s:%d", ip, port)
		events_ch := make(chan *event_pack) //main device event pipe
		go auto_detect_and_read(events_ch, *patern)
		conn, err := net.DialUDP("udp", nil, &net.UDPAddr{
			IP:   net.ParseIP(ip),
			Port: port,
		})
		if err != nil {
			fmt.Println("Dial UDP failed, err:", err)
			return
		}
		defer conn.Close()

		pack_count := 0
		pack_size := 0
		go (func() {
			ticker := time.NewTicker(time.Second * 1)
			for {
				select {
				case <-global_close_signal:
					return
				case <-ticker.C:
					logger.Debugf("send rate: %d Pack/s data sent: %d B/s\r", pack_count, pack_size)
					pack_count = 0
					pack_size = 0
				}
			}
		})()

		data := make([]byte, 4096)
		for {
			select {
			case <-global_close_signal:
				return
			case pack := <-events_ch:
				event_count := len(pack.events)
				data[0] = byte(event_count)
				for i, event := range pack.events {
					offset := 1 + i*8
					binary.LittleEndian.PutUint16(data[offset:offset+2], uint16(event.Type))
					binary.LittleEndian.PutUint16(data[offset+2:offset+4], event.Code)
					binary.LittleEndian.PutUint32(data[offset+4:offset+8], uint32(event.Value))
				}
				name_offset := 1 + event_count*8
				data[name_offset] = byte(pack.dev_type)
				if pack.dev_type == type_keyboard || pack.dev_type == type_mouse {
					pack.dev_name = "rkm"
				}
				copy(data[name_offset+1:], []byte(pack.dev_name))
				data_length := name_offset + 1 + len(pack.dev_name)
				_, err = conn.Write(data[:data_length])
				pack_count++
				pack_size += data_length
				if err != nil {
					fmt.Println("Send data failed, err:", err)
					return
				}
			}
		}
		//=================================================================================================================================
	} else {
		switch *control_mode {
		case "uinput":
		case "inputmanager":
		case "hid":
			if *usingHIDTouchTtyPath == "" {
				logger.Error("hid mode needs the --tty-path argument to set the serial device path")
				os.Exit(1)
			}
		case "otg":
		case "direct":
		default:
			logger.Errorf("unknown mode %s, available modes:uinput,inputmanager,hid,otg,direct", *control_mode)
			os.Exit(1)
		}

		if *configPath == "" {
			logger.Warn("no config file given, using the default config file")
			exePath, _ := os.Executable()
			exeDir := filepath.Dir(exePath)
			*configPath = filepath.Join(exeDir, "default.json")
		}
		if !fileExists(*configPath) {
			bytes, _ := configs.ReadFile("configs/EXAMPLE.JSON")
			logger.Infof("config file created from the template:%v", *configPath)
			os.WriteFile(*configPath, bytes, 0644)
		}
		logger.Infof("using config file: %v", *configPath)
		//=================================================================================================================================
		main_events_ch := make(chan *event_pack)                       //main device event pipe
		mix_touch_event_ch := make(chan *event_pack)                   //touchscreen device event pipe
		u_input_control_ch := make(chan *u_input_control_pack)         //event pipe for the uinput mouse and keyboard control
		fileted_u_input_control_ch := make(chan *u_input_control_pack) //pipe after v-mouse has filtered and intercepted events, if vmouse is not used fileted_u_input_control_ch connects straight to u_input_control_ch

		go auto_detect_and_read(main_events_ch, *patern)
		if !*mixTouchDisabled && (*control_mode == "uinput" || *control_mode == "inputmanager") {
			if *inputTouchEventIndex >= 0 {
				logger.Warnf("real touchscreen device /dev/input/event%d given, other touchscreen devices will be ignored", *inputTouchEventIndex)
				go touch_dev_reader(mix_touch_event_ch, *inputTouchEventIndex)
			} else {
				for index, devType := range get_possible_device_indexes(make(map[int]bool)) {
					if devType == type_touch_screen {
						logger.Infof("touch mixing enabled %s(/dev/input/event%d)", get_dev_name_by_index(index), index)
						go touch_dev_reader(mix_touch_event_ch, index)
						// break
					}
				}
			}
		}

		var touch_control_func touch_control_func

		switch *control_mode {
		case "uinput":
			logger.Info("touch control will use uinput on this device")
			if *uinputMouseKeyboardDisabled {
				go (func() {
					for {
						select {
						case <-global_close_signal:
							return
						case <-fileted_u_input_control_ch:
						}
					}
				})()
			} else {
				go handel_u_input_mouse_keyboard(fileted_u_input_control_ch)
			}
			touch_control_func = handel_touch_using_uinput_touch()
		case "inputmanager":
			logger.Info("touch control will use inputManager on this device")
			if *uinputMouseKeyboardDisabled {
				go (func() {
					for {
						select {
						case <-global_close_signal:
							return
						case <-fileted_u_input_control_ch:
						}
					}
				})()
			} else {
				go handel_u_input_mouse_keyboard(fileted_u_input_control_ch)
			}
			touch_control_func = handel_touch_using_input_manager(*usingInputManagerDisplayID)
		case "hid":
			global_is_wordking_remote = true
			if *usingDeviceRotation < 0 || *usingDeviceRotation > 3 {
				logger.Error("bad rotation parameter, valid values are 0(portrait) 1(landscape) 2(reverse portrait) 3(reverse landscape)")
				return
			}
			logger.Info("touch control will use the serial port to drive an external HID device that sends to the host")
			logger.Infof("serial path: %s", *usingHIDTouchTtyPath)
			logger.Infof("touch orientation: %d", *usingDeviceRotation)
			port, err := OpenSerialWritePipe(*usingHIDTouchTtyPath, 115200)
			if err != nil {
				logger.Errorf("cannot open the serial port: %v", err)
				os.Exit(1)
			}
			go (func() {
				for {
					select {
					case <-global_close_signal:
						return
					case <-fileted_u_input_control_ch:
					}
				}
			})()
			touch_control_func = handel_touch_using_hid_manager(port)
		case "otg":
			global_is_wordking_remote = true
			logger.Info("touch control will emulate an HID device on this device that sends to the host")
			logger.Infof("touch orientation: %d", *usingDeviceRotation)
			global_device_orientation = int32(*usingDeviceRotation)
			touch_control_func = handel_touch_using_otg_manager()
			go (func() {
				for {
					select {
					case <-global_close_signal:
						return
					case <-fileted_u_input_control_ch:
					}
				}
			})()
		case "direct":
			if *uinputMouseKeyboardDisabled {
				go (func() {
					for {
						select {
						case <-global_close_signal:
							return
						case <-fileted_u_input_control_ch:
						}
					}
				})()
			} else {
				go handel_u_input_mouse_keyboard(fileted_u_input_control_ch)
			}
			logger.Info("touch control will write straight to the real device file")
			var direct_touch_index int
			if *inputTouchEventIndex >= 0 {
				logger.Infof("real touchscreen device /dev/input/event%d given, it will be written to directly", *inputTouchEventIndex)
				direct_touch_index = *inputTouchEventIndex
			} else {
				for index, devType := range get_possible_device_indexes(make(map[int]bool)) {
					if devType == type_touch_screen {
						logger.Infof("will write straight to the touchscreen %s(/dev/input/event%d)", get_dev_name_by_index(index), index)
						direct_touch_index = index
						break
					}
				}
			}
			touch_control_func = handel_touch_using_direct_touch(direct_touch_index)
		default:
			logger.Errorf("unknown mode %s, available modes:uinput,inputmanager,hid,otg,direct", *control_mode)
			os.Exit(1)
		}
		pm, _ := InitPluginManager()

		map_switch_signal := make(chan bool) //tell the virtual mouse whether it is in mouse or mapping mode

		touchHandler := InitTouchHandler(
			*configPath,
			main_events_ch,
			touch_control_func,
			u_input_control_ch,
			map_switch_signal,
			*measure_sensitivity_mode,
			pm,
		)
		if !global_is_wordking_remote { //touch mixing is only useful when running on this device
			go touchHandler.mix_touch(mix_touch_event_ch)
			if !*using_v_mouse {
				go listen_device_orientation()
			}
		}
		go touchHandler.auto_handel_view_release(*view_release_timeout)
		go touchHandler.loop_handel_wasd_wheel()
		go touchHandler.loop_handel_rs_move()
		go touchHandler.handel_event()

		if *using_v_mouse {
			ip := net.IPv4(0, 0, 0, 0)
			port := 6533
			if *using_remote_v_mouse != "" {
				s_ip, s_port, err := parseSenderAddress(*using_remote_v_mouse, 6533)
				if err != nil {
					logger.Errorf("failed to parse the simulated cursor display program address: %v", err)
					return
				}
				ip = net.ParseIP(s_ip)
				port = s_port
			}
			v_mouse := init_v_mouse_controller(touchHandler, u_input_control_ch, fileted_u_input_control_ch, map_switch_signal, net.UDPAddr{
				IP:   ip,
				Port: port,
			})
			go v_mouse.main_loop()
			go v_mouse.loop_handel_v_mouse_wheel_move()
		} else {
			go (func() {
				for {
					select {
					case tmp := <-u_input_control_ch:
						fileted_u_input_control_ch <- tmp
					case <-map_switch_signal:
					}
				}
			})()
		}

		if *using_remote_control {
			go udp_event_injector(main_events_ch, *port)
			go uds_event_injector(main_events_ch, *uds_address)
		}

		if *measure_sensitivity_mode {
			go stdin_control_view_move(touchHandler)
		}
		go serve(*port, *configPath, touchHandler.reloadConfigure, pm) //start the server
		exitChan := make(chan os.Signal, 1)
		signal.Notify(exitChan, os.Interrupt, syscall.SIGTERM)
		<-exitChan
		close(global_close_signal)
		logger.Info("stopped")
		time.Sleep(time.Millisecond * 40)
	}
}
