package main

import (
	"fmt"
	"io/ioutil"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bitly/go-simplejson"
	"github.com/kenshaw/evdev"
)

type TouchHandler struct {
	events                  chan *event_pack            //channel that receives events
	touch_control_func      touch_control_func          //channel that sends touch control signals
	u_input                 chan *u_input_control_pack  //channel that sends u_input control signals
	map_on                  bool                        //mapping mode switch
	view_id                 int32                       //touch ID of the view control
	trk                     map[int32]*hz_tracked       //touches that follow a target on the frame engine (view, pointer), by slot
	wheel_id                int32                       //touch ID of the left stick
	allocated_id            []bool                      //allocation state of the 10 touch points
	config                  *simplejson.Json            //mapping config file
	joystickInfo            map[string]*simplejson.Json //all joystick config files, keyed by dev_name
	screen_x                int32                       //screen width
	screen_y                int32                       //screen height
	rel_screen_x            int32
	rel_screen_y            int32
	view_init_x             int32                //initial x of the view mapping
	view_init_y             int32                //initial y of the view mapping
	view_range              int32                //random range
	view_slide_range        int32                //swipe boundary (scaled coordinates, relative to the view center)
	view_slide_range_enable bool                 //swipe boundary switch, when off the screen edge is the outer radius
	view_handoff_delay      int                  //handover delay in ms, how long the old and new touch overlap
	view_action_select      struct{ x, y int32 } //view mapping point chosen by the user
	view_release_pending    int32                //old touch id waiting for its delayed release during a handover, -1 means none
	view_current_x          int32                //current x of the view mapping
	view_current_y          int32                //current y of the view mapping
	view_speed_x            int32                //view speed along x
	view_speed_y            int32                //view speed along y
	rs_speed_x              float64
	rs_speed_y              float64
	wheel_land_x, wheel_land_y int32 //where the last wheel touch really landed (anchor included)
	wheel_sub               hz_subpx //fractions of the current stick touch (SUBPIXEL)
	wheel_lfx, wheel_lfy    float64  //last position sent to the stick touch
	wheel_dir_x, wheel_dir_y float64 //direction of the held target from the stick centre
	wheel_reach             float64  //sprint reach factor of the current stick touch (1 = none)
	wheel_init_x            int32 //initial x of the left stick mapping
	wheel_init_y            int32 //initial y of the left stick mapping
	wheel_range             int32 //x axis range of the left stick
	wheel_wasd              []string
	view_lock               sync.Mutex //lock for view control, used by auto release and control
	wheel_lock              sync.Mutex //lock for left stick control, used by auto release and control
	touch_control_lock      sync.Mutex
	auto_release_view_count int32    //auto release timer, reset on view movement, otherwise +1 every 100ms, auto release after 1s
	abs_last                sync.Map //previous abs value, used for gamepads
	using_joystick_name     string   //gamepad currently in use. Dead zones differ per gamepad, but several can be plugged in at once, so the one that sent the latest event is used for the dead zone config
	ls_wheel_released       bool     //left stick wheel released
	wasd_wheel_released     bool     //wasd wheel released, the wheel is only released when both are released
	wheel_pos_last_x        int32    //previous x of the wasd wheel
	wheel_pos_last_y        int32    //previous y of the wasd wheel
	wasd_wheel_target_x     int32    //current wasd target x
	wasd_wheel_target_y     int32    //current wasd target y
	wasd_up_down_statues    []bool
	key_action_state_save   sync.Map
	hz                      atomic.Pointer[hz_runtime] //humanizer, nil = off
	BTN_SELECT_UP_DOWN      int32
	// KEYBOARD_SWITCH_KEY_NAME  string
	KEYBOARD_SWITCH_KEY_NAME_S map[string]bool //key set that toggles the mapping from the keyboard
	map_switch_signal          chan bool
	map_temporary_off          bool
	measure_sensitivity_mode   bool  //calculation mode
	total_move_x               int32 //total view movement x
	total_move_y               int32 //total view movement y
	wheel_shift_enable         bool  //shift wheel enabled
	wheel_shift_switch_enable  bool  //shift wheel switch or long press
	wheel_shift_range          int32
	pm                         *PluginManager
}

const (
	TouchActionRequire int8 = 0
	TouchActionRelease int8 = 1
	TouchActionMove    int8 = 2
)

const (
	TouchActionResetResolution int8 = 3
)

const (
	UInput_mouse_move  int8 = 0
	UInput_mouse_btn   int8 = 1
	UInput_mouse_wheel int8 = 2
	UInput_key_event   int8 = 3
)

const (
	DOWN int32 = 1
	UP   int32 = 0
)

var UDF map[int32](string) = map[int32](string){
	DOWN: "🟢",
	UP:   "🔴",
}

const (
	Wheel_action_move    int8 = 1
	Wheel_action_land    int8 = 2 // puts the touch down at the anchor and does not move it
	Wheel_action_release int8 = 0
)

const (
	touch_pos_scale uint8 = 8
	// touch_pos_scale uint8 = 0
)

var HAT_D_U map[string]([]int32) = map[string]([]int32){
	"0.5_1.0": []int32{1, DOWN},
	"0.5_0.0": []int32{0, DOWN},
	"1.0_0.5": []int32{1, UP},
	"0.0_0.5": []int32{0, UP},
}

var HAT0_KEY_NAME map[string][]string = map[string][]string{
	"HAT0X": {"BTN_DPAD_LEFT", "BTN_DPAD_RIGHT"},
	"HAT0Y": {"BTN_DPAD_UP", "BTN_DPAD_DOWN"},
}

func rand_offset() int32 {
	return rand.Int31n(20) - 10
}

// thumb_drift: smooth, correlated wander (Ornstein-Uhlenbeck) instead of
// white noise, so the wheel point drifts like a thumb rather than scribbling.
// Called every ~4ms tick. Tune with the three constants below.
const (
	drift_theta = 0.015 // pull back to centre per tick (lower = slower, wider drift)
	drift_sigma = 0.069 // random push per tick, stationary sd = sigma/sqrt(2*theta) ~ 0.4 px
	drift_limit = 1.0   // hard clamp in px
)

type thumb_drift struct {
	x, y float64
}

// step advances the drift one tick. scale is DRIFT_SCALE.WHEEL (1 = as tuned, 0 freezes it).
func (d *thumb_drift) step(scale float64) (int32, int32) {
	lim := drift_limit * scale
	d.x += -drift_theta*d.x + scale*drift_sigma*rand.NormFloat64()
	d.y += -drift_theta*d.y + scale*drift_sigma*rand.NormFloat64()
	d.x = math.Max(-lim, math.Min(lim, d.x))
	d.y = math.Max(-lim, math.Min(lim, d.y))
	return int32(math.Round(d.x)), int32(math.Round(d.y))
}

// wheel_chain says whether the WASD wheel runs the thumb chain and how strong
// its drift and spring noise are. Without the humanizer it is the stock chain
// at scale 1; with it, HUMANIZE.WHEEL=false turns the chain off and
// DRIFT_SCALE.WHEEL scales it.
func (self *TouchHandler) wheel_chain() (bool, float64) {
	rt := self.hz.Load()
	if rt == nil {
		return true, 1
	}
	if !rt.wheel {
		return false, 0
	}
	return true, rt.eng.scale(hz_wheel)
}

func InitTouchHandler(
	mapperFilePath string,
	events chan *event_pack,
	touch_control_func touch_control_func,
	u_input chan *u_input_control_pack,
	map_switch_signal chan bool,
	measure_sensitivity_mode bool,
	pm *PluginManager,
) *TouchHandler {
	rand.Seed(time.Now().UnixNano())

	//check that the mapperFilePath file exists
	if _, err := os.Stat(mapperFilePath); os.IsNotExist(err) {
		logger.Errorf("mapping config file not found : %s ", mapperFilePath)
		os.Exit(1)
	} else {
		logger.Infof("using mapping config file : %s ", mapperFilePath)
	}

	content, _ := ioutil.ReadFile(mapperFilePath)
	config_json, _ := simplejson.NewJson(content)

	joystickInfo := make(map[string]*simplejson.Json)
	//gamepad info of the remote controller
	rjsJson := []byte(`{
    "DEADZONE": {
        "LS": [
            0.05,
            0.05
        ],
        "RS": [
            0.05,
            0.05
        ]
    },
    "ABS": {
        "7": {
            "name": "HAT0Y",
            "range": [
                -1,
                1
            ],
            "reverse": false
        },
        "6": {
            "name": "HAT0X",
            "range": [
                -1,
                1
            ],
            "reverse": false
        },
        "0": {
            "name": "LS_X",
            "range": [
                -32767,
                32767
            ],
            "reverse": false
        },
        "1": {
            "name": "LS_Y",
            "range": [
                -32767,
                32767
            ],
            "reverse": false
        },
		"2": {
            "name": "RS_X",
            "range": [
                -32767,
                32767
            ],
            "reverse": false
        },
        "3": {
            "name": "RS_Y",
            "range": [
                -32767,
				32767
            ],
            "reverse": false
        },
        "4": {
            "name": "LT",
            "range": [
                -1023,
                1023
            ],
            "reverse": false
        },
        "5": {
            "name": "RT",
            "range": [
                -1023,
                1023
            ],
            "reverse": false
        }
        
    },
    "BTN": {
        "0": "BTN_A",
        "1": "BTN_B",
        "2": "BTN_X",
        "3": "BTN_Y",
        "8": "BTN_LS",
        "9": "BTN_RS",
        "4": "BTN_LB",
        "5": "BTN_RB",
        "6": "BTN_SELECT",
        "7": "BTN_START",
        "10": "BTN_HOME"
    },
    "MAP_KEYBOARD": {
        "BTN_LT": "BTN_RIGHT",
        "BTN_RT": "BTN_LEFT",
        "BTN_DPAD_UP": "KEY_UP",
        "BTN_DPAD_LEFT": "KEY_LEFT",
        "BTN_DPAD_RIGHT": "KEY_RIGHT",
        "BTN_DPAD_DOWN": "KEY_DOWN",
        "BTN_A": "KEY_ENTER",
        "BTN_B": "KEY_BACK",
        "BTN_SELECT": "KEY_COMPOSE",
        "BTN_THUMBL": "KEY_HOME"
    }
}`)
	rjsJsonObj, err := simplejson.NewJson(rjsJson)
	if err != nil {
		logger.Errorf("Failed to parse rjs joystick config: %v", err)
		os.Exit(1)
	}
	joystickInfo["rjs"] = rjsJsonObj
	//check if dir ./joystickInfos exists
	path, _ := exec.LookPath(os.Args[0])
	abs, _ := filepath.Abs(path)
	workingDir, _ := filepath.Split(abs)
	joystickInfosDir := filepath.Join(workingDir, "joystickInfos")
	if _, err := os.Stat(joystickInfosDir); os.IsNotExist(err) {
		logger.Warnf("%s folder does not exist, no gamepad config file loaded", joystickInfosDir)
	} else {
		files, _ := ioutil.ReadDir(joystickInfosDir)
		for _, file := range files {
			if file.IsDir() {
				continue
			}
			if file.Name()[len(file.Name())-5:] != ".json" {
				continue
			}
			// content, _ := ioutil.ReadFile("./joystickInfos/" + file.Name())
			content, _ := ioutil.ReadFile(filepath.Join(joystickInfosDir, file.Name()))
			info, _ := simplejson.NewJson(content)
			joystickInfo[file.Name()[:len(file.Name())-5]] = info
			logger.Infof("gamepad config file loaded : %s", file.Name())
		}
	}

	// logger.Infof("joystickInfo:%v", joystickInfo)

	abs_last_map := sync.Map{}

	abs_last_map.Store("HAT0X", 0.5)
	abs_last_map.Store("HAT0Y", 0.5)
	abs_last_map.Store("LT", 0.0)
	abs_last_map.Store("RT", 0.0)
	abs_last_map.Store("LS_X", 0.5)
	abs_last_map.Store("LS_Y", 0.5)
	abs_last_map.Store("RS_X", 0.5)
	abs_last_map.Store("RS_Y", 0.5)

	screenSizeX := config_json.Get("SCREEN").Get("SIZE").GetIndex(0).MustInt()
	screenSizeY := config_json.Get("SCREEN").Get("SIZE").GetIndex(1).MustInt()
	global_screen_x = int32(screenSizeX)
	global_screen_y = int32(screenSizeY)

	// update the external screen scaling function
	if global_external_screen_scale_enabled {
		global_external_screen_scale_func = createScreenScaler(
			int32(screenSizeX), int32(screenSizeY),
			global_external_screen_x, global_external_screen_y,
		)
		logger.Infof("external screen scaling updated: device %dx%d -> screen %dx%d", screenSizeX, screenSizeY, global_external_screen_x, global_external_screen_y)
	}

	KEYBOARD_SWITCH_KEY_NAME_S := make(map[string]bool)
	for _, key := range config_json.Get("MOUSE").Get("SWITCH_KEYS").MustStringArray() {
		if key != "" {
			KEYBOARD_SWITCH_KEY_NAME_S[key] = true
		} else {
			logger.Warnf("the mapping config has an empty keyboard toggle key, check the config file")
		}
	}
	if pm != nil {
		var shift_range int32 = int32(config_json.Get("WHEEL").Get("RANGE").MustFloat64() * float64(screenSizeX))
		if config_json.Get("WHEEL").Get("SHIFT_RANGE_ENABLE").MustBool() == true {
			shift_range = int32(config_json.Get("WHEEL").Get("SHIFT_RANGE").MustFloat64() * float64(screenSizeX))
		}
		pm.update_wheel_config(
			int32(config_json.Get("WHEEL").Get("RANGE").MustFloat64()*float64(screenSizeX)),
			shift_range,
			int32(config_json.Get("WHEEL").Get("POS").GetIndex(0).MustFloat64()*float64(screenSizeX)),
			int32(config_json.Get("WHEEL").Get("POS").GetIndex(1).MustFloat64()*float64(screenSizeY)),
			int32(screenSizeX),
			int32(screenSizeY),
		)
	}

	th := &TouchHandler{
		events:             events,
		touch_control_func: touch_control_func,
		u_input:            u_input,
		map_on:             false, //false
		view_id:            -1,
		wheel_id:           -1,
		allocated_id:       make([]bool, 12),
		// ^^^ more than 12 can be created, the white dots are just not shown
		config:             config_json,
		joystickInfo:       joystickInfo,
		screen_x:           int32(screenSizeX),
		screen_y:           int32(screenSizeY),
		rel_screen_x:       int32(screenSizeX),
		rel_screen_y:       int32(screenSizeY),
		view_init_x:        int32(config_json.Get("MOUSE").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX)),
		view_init_y:        int32(config_json.Get("MOUSE").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY)),
		view_range:         int32(config_json.Get("MOUSE").Get("RANGE").MustFloat64() * float64(screenSizeX)),
		view_slide_range:   int32(config_json.Get("MOUSE").Get("SLIDE_RANGE").MustFloat64() * 0x7ffffffe),
		view_slide_range_enable: config_json.Get("MOUSE").Get("SLIDE_RANGE_ENABLE").MustBool(),
		view_handoff_delay:      getViewHandoffDelay(config_json),
		view_action_select: struct{ x, y int32 }{-1, -1},
		view_release_pending: -1,
		view_current_x:     int32(config_json.Get("MOUSE").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX)),
		view_current_y:     int32(config_json.Get("MOUSE").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY)),
		view_speed_x:       int32(config_json.Get("MOUSE").Get("SPEED").GetIndex(0).MustFloat64() * 0x7ffffffe / float64(screenSizeX)),
		view_speed_y:       int32(config_json.Get("MOUSE").Get("SPEED").GetIndex(1).MustFloat64() * 0x7ffffffe / float64(screenSizeX)),
		// rs_speed_x:     config_json.Get("MOUSE").Get("RS_SPEED").GetIndex(0).MustFloat64(),
		// rs_speed_y:     config_json.Get("MOUSE").Get("RS_SPEED").GetIndex(1).MustFloat64(),
		rs_speed_x:   32,
		rs_speed_y:   32,
		wheel_init_x: int32(config_json.Get("WHEEL").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX)),
		wheel_init_y: int32(config_json.Get("WHEEL").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY)),
		wheel_range:  int32(config_json.Get("WHEEL").Get("RANGE").MustFloat64() * float64(screenSizeX)),
		wheel_wasd: []string{
			config_json.Get("WHEEL").Get("WASD").GetIndex(0).MustString(),
			config_json.Get("WHEEL").Get("WASD").GetIndex(1).MustString(),
			config_json.Get("WHEEL").Get("WASD").GetIndex(2).MustString(),
			config_json.Get("WHEEL").Get("WASD").GetIndex(3).MustString(),
		},
		view_lock:               sync.Mutex{},
		wheel_lock:              sync.Mutex{},
		touch_control_lock:      sync.Mutex{},
		auto_release_view_count: 0,
		abs_last:                abs_last_map,
		using_joystick_name:     "",
		ls_wheel_released:       true,
		wasd_wheel_released:     true,
		wheel_pos_last_x:        int32(config_json.Get("WHEEL").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX)),
		wheel_pos_last_y:        int32(config_json.Get("WHEEL").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY)),
		wasd_wheel_target_x:     int32(config_json.Get("WHEEL").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX)),
		wasd_wheel_target_y:     int32(config_json.Get("WHEEL").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY)),
		wasd_up_down_statues:    make([]bool, 5), //wasd state, and the shift state while shift is enabled
		key_action_state_save:   sync.Map{},
		BTN_SELECT_UP_DOWN:      0,
		// KEYBOARD_SWITCH_KEY_NAME:  config_json.Get("MOUSE").Get("SWITCH_KEY").MustString(),
		KEYBOARD_SWITCH_KEY_NAME_S: KEYBOARD_SWITCH_KEY_NAME_S,
		map_switch_signal:          map_switch_signal,
		map_temporary_off:          false,
		measure_sensitivity_mode:   measure_sensitivity_mode,
		wheel_shift_enable:         config_json.Get("WHEEL").Get("SHIFT_RANGE_ENABLE").MustBool(),
		wheel_shift_switch_enable:  config_json.Get("WHEEL").Get("SHIFT_RANGE_SWITCH_ENABLE").MustBool(),
		wheel_shift_range:          int32(config_json.Get("WHEEL").Get("SHIFT_RANGE").MustFloat64() * float64(screenSizeX)),
		pm:                         pm,
	}
	th.hz_configure(config_json, mapperFilePath)
	return th
}

// handover delay (overlap of old and new touch), falls back to the default 7ms (about one 120Hz frame) when missing or <=0
func getViewHandoffDelay(config_json *simplejson.Json) int {
	d := config_json.Get("MOUSE").Get("HANDOFF_DELAY").MustInt()
	if d <= 0 {
		return 7
	}
	return d
}

func (self *TouchHandler) reloadConfigure(mapperFilePath string) {
	if self.map_on {
		self.switch_map_mode()
	}
	if _, err := os.Stat(mapperFilePath); os.IsNotExist(err) {
		logger.Errorf("mapping config file not found : %s ", mapperFilePath)
		os.Exit(1)
	} else {
		logger.Infof("using mapping config file : %s ", mapperFilePath)
	}
	content, _ := ioutil.ReadFile(mapperFilePath)
	config_json, _ := simplejson.NewJson(content)
	screenSizeX := config_json.Get("SCREEN").Get("SIZE").GetIndex(0).MustInt()
	screenSizeY := config_json.Get("SCREEN").Get("SIZE").GetIndex(1).MustInt()
	global_screen_x = int32(screenSizeX)
	global_screen_y = int32(screenSizeY)

	// update the external screen scaling function
	if global_external_screen_scale_enabled {
		global_external_screen_scale_func = createScreenScaler(
			int32(screenSizeX), int32(screenSizeY),
			global_external_screen_x, global_external_screen_y,
		)
		logger.Infof("external screen scaling updated: device %dx%d -> screen %dx%d", screenSizeX, screenSizeY, global_external_screen_x, global_external_screen_y)
	}

	self.config = config_json
	self.screen_x = int32(screenSizeX)
	self.screen_y = int32(screenSizeY)
	self.rel_screen_x = int32(screenSizeX)
	self.rel_screen_y = int32(screenSizeY)
	self.view_init_x = int32(config_json.Get("MOUSE").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX))
	self.view_init_y = int32(config_json.Get("MOUSE").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY))
	self.view_range = int32(config_json.Get("MOUSE").Get("RANGE").MustFloat64() * float64(screenSizeX))
	self.view_slide_range = int32(config_json.Get("MOUSE").Get("SLIDE_RANGE").MustFloat64() * 0x7ffffffe)
	self.view_slide_range_enable = config_json.Get("MOUSE").Get("SLIDE_RANGE_ENABLE").MustBool()
	self.view_handoff_delay = getViewHandoffDelay(config_json)
	self.hz_configure(config_json, mapperFilePath)
	self.view_current_x = int32(config_json.Get("MOUSE").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX))
	self.view_current_y = int32(config_json.Get("MOUSE").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY))
	self.view_speed_x = int32(config_json.Get("MOUSE").Get("SPEED").GetIndex(0).MustFloat64() * 0x7ffffffe / float64(screenSizeX))
	self.view_speed_y = int32(config_json.Get("MOUSE").Get("SPEED").GetIndex(1).MustFloat64() * 0x7ffffffe / float64(screenSizeX))
	self.wheel_init_x = int32(config_json.Get("WHEEL").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX))
	self.wheel_init_y = int32(config_json.Get("WHEEL").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY))
	self.wheel_range = int32(config_json.Get("WHEEL").Get("RANGE").MustFloat64() * float64(screenSizeX))
	self.view_action_select = struct{ x, y int32 }{-1, -1}
	self.wheel_wasd = []string{
		config_json.Get("WHEEL").Get("WASD").GetIndex(0).MustString(),
		config_json.Get("WHEEL").Get("WASD").GetIndex(1).MustString(),
		config_json.Get("WHEEL").Get("WASD").GetIndex(2).MustString(),
		config_json.Get("WHEEL").Get("WASD").GetIndex(3).MustString(),
	}
	self.wheel_pos_last_x = int32(config_json.Get("WHEEL").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX))
	self.wheel_pos_last_y = int32(config_json.Get("WHEEL").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY))
	self.wasd_wheel_target_x = int32(config_json.Get("WHEEL").Get("POS").GetIndex(0).MustFloat64() * float64(screenSizeX))
	self.wasd_wheel_target_y = int32(config_json.Get("WHEEL").Get("POS").GetIndex(1).MustFloat64() * float64(screenSizeY))
	// self.KEYBOARD_SWITCH_KEY_NAME = config_json.Get("MOUSE").Get("SWITCH_KEY").MustString()
	// self.KEYBOARD_SWITCH_KEY_NAME_S = config_json.Get("MOUSE").Get("SWITCH_KEYS").MustStringArray()
	self.KEYBOARD_SWITCH_KEY_NAME_S = make(map[string]bool)
	for _, key := range config_json.Get("MOUSE").Get("SWITCH_KEYS").MustStringArray() {
		if key != "" {
			self.KEYBOARD_SWITCH_KEY_NAME_S[key] = true
		} else {
			logger.Warnf("the mapping config has an empty keyboard toggle key, check the config file")
		}
	}

	self.wheel_shift_enable = config_json.Get("WHEEL").Get("SHIFT_RANGE_ENABLE").MustBool()
	self.wheel_shift_range = int32(config_json.Get("WHEEL").Get("SHIFT_RANGE").MustFloat64() * float64(screenSizeX))

	if self.pm != nil {
		var shift_range int32 = int32(config_json.Get("WHEEL").Get("RANGE").MustFloat64() * float64(screenSizeX))
		if config_json.Get("WHEEL").Get("SHIFT_RANGE_ENABLE").MustBool() == true {
			shift_range = int32(config_json.Get("WHEEL").Get("SHIFT_RANGE").MustFloat64() * float64(screenSizeX))
		}
		self.pm.update_wheel_config(
			int32(config_json.Get("WHEEL").Get("RANGE").MustFloat64()*float64(screenSizeX)),
			shift_range,
			int32(config_json.Get("WHEEL").Get("POS").GetIndex(0).MustFloat64()*float64(screenSizeX)),
			int32(config_json.Get("WHEEL").Get("POS").GetIndex(1).MustFloat64()*float64(screenSizeY)),
			int32(screenSizeX),
			int32(screenSizeY),
		)
	}

}

func (self *TouchHandler) get_scaled_pos(x int32, y int32) (int32, int32) {
	return int32(int64(x) * 0x7ffffffe / int64(self.rel_screen_x)), int32(int64(y) * 0x7ffffffe / int64(self.rel_screen_y))
}

func (self *TouchHandler) touch_require(x int32, y int32, scale bool) int32 {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	for i, v := range self.allocated_id {
		if !v {
			self.allocated_id[i] = true
			if scale {
				scaled_x, scaled_y := self.get_scaled_pos(x, y)
				self.send_touch_control_pack(TouchActionRequire, int32(i), scaled_x, scaled_y)
			} else {
				self.send_touch_control_pack(TouchActionRequire, int32(i), x, y)
			}
			logger.Debugf("touch require [%v] => (%v,%v)", i, x, y)
			if hz_fx.enabled() {
				hz_fx.note("down", int32(i), x, y, "")
			}
			return int32(i)
		}
	}
	return -1
}

func (self *TouchHandler) touch_release(id int32) int32 {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	if t, ok := self.trk[id]; ok { // the engine lets it fall, then frees the slot
		t.release()
		return -1
	}
	logger.Debugf("touch release [%v]", id)
	if id != -1 {
		self.allocated_id[int(id)] = false
		self.send_touch_control_pack(TouchActionRelease, id, -1, -1)
		if hz_fx.enabled() {
			hz_fx.note("up", id, 0, 0, "")
		}
	}
	return -1
}

func (self *TouchHandler) touch_move(id int32, x int32, y int32, scale bool) {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	logger.Debugf("touch move to (%v,%v) [%v]", x, y, id)
	if t, ok := self.trk[id]; ok {
		if scale {
			x, y = self.get_scaled_pos(x, y)
		}
		t.set(x, y)
		return
	}
	if id != -1 {
		if scale {
			scaled_x, scaled_y := self.get_scaled_pos(x, y)
			self.send_touch_control_pack(TouchActionMove, id, scaled_x, scaled_y)
		} else {
			self.send_touch_control_pack(TouchActionMove, id, x, y)
		}

	}
}

func (self *TouchHandler) u_input_control(action int8, arg1 int32, arg2 int32) {
	self.u_input <- &u_input_control_pack{
		action: action,
		arg1:   arg1,
		arg2:   arg2,
	}
}

func (self *TouchHandler) send_touch_control_pack(action int8, id int32, x int32, y int32) {
	self.touch_control_func(touch_control_pack{
		action:   action,
		id:       id,
		x:        x,
		y:        y,
		screen_x: self.screen_x,
		screen_y: self.screen_y,
	})
}

func (self *TouchHandler) loop_handel_rs_move() {
	for {
		select {
		case <-global_close_signal:
			return
		default:
			rs_x, rs_y := self.getStick("RS")
			if rs_x != 0.5 || rs_y != 0.5 {
				if self.map_on {
					self.handel_view_move(int32((rs_x-0.5)*self.rs_speed_x), int32((rs_y-0.5)*self.rs_speed_y))
				} else {
					self.u_input_control(UInput_mouse_move, int32((rs_x-0.5)*24), int32((rs_y-0.5)*24))
				}
			}
			time.Sleep(time.Duration(4) * time.Millisecond) //250HZ
		}
	}
}

func (self *TouchHandler) getViewStartPos() (int32, int32) {
	if self.view_action_select.x != -1 && self.view_action_select.y != -1 {
		return self.get_scaled_pos(self.view_action_select.x, self.view_action_select.y)
	} else {
		if self.view_range < 2 {
			return self.get_scaled_pos(self.view_init_x, self.view_init_y)
		} else {
			return self.get_scaled_pos(self.view_init_x+rand.Int31n(self.view_range*2)-self.view_range, self.view_init_y+rand.Int31n(self.view_range*2)-self.view_range)
		}
	}
}

func (self *TouchHandler) handel_view_move(offset_x int32, offset_y int32) { //view movement
	if view_blocked() { return }
	self.view_lock.Lock()
	defer self.view_lock.Unlock()
	if self.measure_sensitivity_mode {
		self.total_move_x += offset_x
		self.total_move_y += offset_y
		logger.Infof("total_move_x:%v\ttotal_move_y:%v", self.total_move_x, self.total_move_y)
	}
	self.auto_release_view_count = 0
	if self.view_id == -1 {
		// self.view_current_x, self.view_current_y = self.get_scaled_pos(self.view_init_x+rand_offset(), self.view_init_y+rand_offset())
		self.view_current_x, self.view_current_y = self.getViewStartPos()
		self.view_id = self.touch_require_t(self.view_current_x, self.view_current_y, hz_drag)
	}
	self.view_current_x += offset_x * self.view_speed_x
	self.view_current_y += offset_y * self.view_speed_y
	// swipe boundary check (only for regular view swiping)
	slide_out := false
	if self.view_action_select.x == -1 && self.view_action_select.y == -1 {
		if self.view_slide_range_enable && self.view_slide_range > 0 {
			// outer radius on: square area around the view center
			init_sx, init_sy := self.get_scaled_pos(self.view_init_x, self.view_init_y)
			slide_out = self.view_current_x < init_sx-self.view_slide_range || self.view_current_x > init_sx+self.view_slide_range ||
				self.view_current_y < init_sy-self.view_slide_range || self.view_current_y > init_sy+self.view_slide_range
		}
		// outer radius off: the screen edge is the limit, with a <0 fallback check below (scaled coordinates cover 0~0x7ffffffe, int32 overflow means the edge was hit)
	}
	if slide_out || self.view_current_x < 0 || self.view_current_y < 0 { //beyond the swipe boundary or the screen edge (scaled coordinate overflow), go back to the middle and pick a new point
		// new touch is registered at once (random point inside the inner radius), the old touch is released 5~10ms later, so the touch stays continuous without a gap
		self.view_current_x, self.view_current_y = self.getViewStartPos()
		tmp_view_id := self.touch_require_t(self.view_current_x, self.view_current_y, hz_drag)
		old_view_id := self.view_id
		self.view_id = tmp_view_id
		self.view_current_x += offset_x * self.view_speed_x
		self.view_current_y += offset_y * self.view_speed_y
		self.touch_move(tmp_view_id, self.view_current_x, self.view_current_y, false)
		// if the old touch of the previous handover is still not released (extreme consecutive overflow), release it first
		if self.view_release_pending != -1 {
			self.touch_release(self.view_release_pending)
			self.view_release_pending = -1
		}
		self.view_release_pending = old_view_id
		go (func() {
			time.Sleep(time.Duration(self.view_handoff_delay) * time.Millisecond) //handover delay, how long the old and new touch overlap, prevents a broken touch
			self.view_lock.Lock()
			defer self.view_lock.Unlock()
			if self.view_release_pending == old_view_id {
				self.view_release_pending = -1
				self.touch_release(old_view_id)
			}
		})()
	} else {
		self.touch_move(self.view_id, self.view_current_x, self.view_current_y, false)
	}

}

func (self *TouchHandler) auto_handel_view_release(timeout int) { //view release
	if timeout == 0 {
		return
	} else {
		for {
			select {
			case <-global_close_signal:
				return
			default:
				self.view_lock.Lock()
				if self.view_id != -1 && self.view_action_select.x == -1 && self.view_action_select.y == -1 {
					self.auto_release_view_count += 1
					if self.auto_release_view_count > int32(timeout/50) { //released after 200ms without movement
						self.auto_release_view_count = 0
						self.view_id = self.touch_release(self.view_id)
					}
				}
				self.view_lock.Unlock()
				time.Sleep(time.Duration(50) * time.Millisecond)
			}
		}
	}
}

func (self *TouchHandler) handel_wheel_action(action int8, abs_x int32, abs_y int32) {
	self.wheel_action(action, abs_x, abs_y, 0, 0, false)
}

// wheel_action is handel_wheel_action; with usef a move goes to the fractional position (fx, fy).
func (self *TouchHandler) wheel_action(action int8, abs_x int32, abs_y int32, fx, fy float64, usef bool) {
	self.wheel_lock.Lock()
	if action == Wheel_action_release { //release
		if self.wheel_id != -1 {
			if hz_fx.enabled() {
				hz_fx.note("wheel_up", self.wheel_id, self.wheel_pos_last_x, self.wheel_pos_last_y, "")
			}
			self.wheel_id = self.touch_release(self.wheel_id)
			self.wheel_reach = 1
		}
	} else if action == Wheel_action_move || action == Wheel_action_land { //move
		if self.wheel_id == -1 { //if there was no press before the move
			ox, oy := int32(0), int32(0)
			rt := self.hz.Load()
			if rt != nil {
				if dx, dy, ok := rt.wm.land_offset(self.wheel_dir_x, self.wheel_dir_y); ok {
					ox, oy = int32(math.Round(dx)), int32(math.Round(dy)) // a real thumb lands near the stick, a little toward where it pushes next
				} else {
					ox, oy = anchor_offset() // a thumb never lands on the same pixel twice; the held target itself stays put
				}
				self.wheel_reach = rt.wm.reach_scale()
			}
			if rt != nil && rt.wm.sub {
				self.wheel_sub.land()
				lx, ly := self.wheel_sub.apply(float64(self.wheel_init_x+ox), float64(self.wheel_init_y+oy), true)
				self.wheel_id = self.touch_require_f(lx, ly)
				self.wheel_lfx, self.wheel_lfy = lx, ly
			} else {
				self.wheel_id = self.touch_require(self.wheel_init_x+ox, self.wheel_init_y+oy, true)
				self.wheel_lfx, self.wheel_lfy = float64(self.wheel_init_x+ox), float64(self.wheel_init_y+oy)
			}
			self.wheel_land_x, self.wheel_land_y = self.wheel_init_x+ox, self.wheel_init_y+oy
			if hz_fx.enabled() {
				hz_fx.note("wheel_down", self.wheel_id, self.wheel_init_x+ox, self.wheel_init_y+oy, fmt.Sprintf("anchor=%d:%d fx=%.2f fy=%.2f reach=%.3f", ox, oy, self.wheel_lfx, self.wheel_lfy, self.wheel_reach))
			}
		}
		if action == Wheel_action_move {
			if usef {
				self.touch_move_f(self.wheel_id, fx, fy)
				self.wheel_lfx, self.wheel_lfy = fx, fy
			} else {
				self.touch_move(self.wheel_id, abs_x, abs_y, true)
				self.wheel_lfx, self.wheel_lfy = float64(abs_x), float64(abs_y)
			}
		}
	}
	self.wheel_lock.Unlock()
}

func (self *TouchHandler) get_wasd_now_target() (int32, int32, int32, int32) { //get the wasd wheel target position from the current wasd state
	var x int32 = 0
	var y int32 = 0
	if self.wasd_up_down_statues[0] {
		y -= 1
	}
	if self.wasd_up_down_statues[2] {
		y += 1
	}
	if self.wasd_up_down_statues[1] {
		x -= 1
	}
	if self.wasd_up_down_statues[3] {
		x += 1
	}
	wheel_range := self.wheel_range
	if self.wasd_up_down_statues[4] {
		wheel_range = self.wheel_shift_range
	}
	if x*y == 0 {
		// logger.Warnf("%v  %v", self.wheel_init_x+x*wheel_range, self.wheel_init_y+y*wheel_range)
		return self.wheel_init_x + x*wheel_range, self.wheel_init_y + y*wheel_range, x, y
	} else {
		// logger.Warnf("%v  %v", self.wheel_init_x+x*wheel_range*707/1000, self.wheel_init_y+y*wheel_range*707/1000)
		return self.wheel_init_x + x*wheel_range*707/1000, self.wheel_init_y + y*wheel_range*707/1000, x, y
	}
}

// wheel_send sends one wheel position and logs it for the forensics.
func (self *TouchHandler) wheel_send(px, py, tx, ty, rx, ry int32, extra string) {
	self.wheel_send_frame(hz_wheel_frame{px: px, py: py, tx: tx, ty: ty, rx: rx, ry: ry, fx: float64(px), fy: float64(py), extra: extra})
}

// wheel_send_frame sends one stick frame. With SUBPIXEL on it goes out with the fractions of a
// panel (hz_subpx), otherwise as the whole pixel it always was.
func (self *TouchHandler) wheel_send_frame(f hz_wheel_frame) {
	px, py := f.px, f.py
	if rt := self.hz.Load(); rt != nil && rt.wm.sub {
		fx, fy := self.wheel_sub.apply(f.fx, f.fy, f.still)
		self.wheel_action(Wheel_action_move, px, py, fx, fy, true)
	} else {
		self.handel_wheel_action(Wheel_action_move, px, py)
	}
	if hz_fx.enabled() {
		hz_fx.note("wheel_move", self.wheel_id, px, py, fmt.Sprintf("t=%d:%d r=%d:%d sh=%d %s", f.tx, f.ty, f.rx, f.ry, b2i(self.wasd_up_down_statues[4]), f.extra))
	}
}

// hz_wheel_frame is one stick position that is ready to be reported: where it is, the held
// target and the log text. The panel loop below sends the newest one on its frame grid.
type hz_wheel_frame struct {
	ok             bool
	px, py, tx, ty int32
	rx, ry         int32
	fx, fy         float64 // the position before the rounding (the sub-pixel output starts from it)
	still          bool    // a touch that has just landed: its frames repeat the landing point
	extra          string
}

// wheel_fall sends the falling TOUCH_MAJOR frames of a real thumb coming off the glass: four
// frames on the panel grid at the position it left from, then the caller releases the touch.
func (self *TouchHandler) wheel_fall(f hz_wheel_frame, hz float64) {
	a := hz_attrs.Load()
	if a == nil || self.wheel_id == -1 {
		return
	}
	if hz <= 0 {
		hz = wheel_frame_hz
	}
	cdx, cdy := 0.0, 0.0
	if rt := self.hz.Load(); rt != nil {
		cdx, cdy = hz_lift_carry(rt.wm.carry)
	}
	x0, y0 := self.wheel_lfx, self.wheel_lfy
	ix, iy := float64(self.wheel_init_x), float64(self.wheel_init_y)
	if lim := math.Max(float64(self.wheel_shift_range)*1.1, math.Hypot(x0-ix, y0-iy)); math.Hypot(x0+cdx-ix, y0+cdy-iy) > lim {
		cdx, cdy = -cdx, -cdy // the thumb does not leave past the reach it had
	}
	period := time.Duration(float64(time.Second) / hz)
	next := time.Now()
	for k := 0; k < hz_lift_frames; k++ {
		next = next.Add(period)
		hz_wait(next, true)
		if self.wheel_id == -1 {
			return
		}
		u := hz_ease(float64(k+1) / float64(hz_lift_frames))
		m := int32(0) // 0: the normal TOUCH_MAJOR of the touch
		if j := k - (hz_lift_frames - hz_down_frames); j >= 0 {
			m = a.fall(self.wheel_id, j)
		}
		self.hz_move(self.wheel_id, x0+cdx*u, y0+cdy*u, m)
		if hz_fx.enabled() {
			hz_fx.note("wheel_fall", self.wheel_id, int32(math.Round(x0+cdx*u)), int32(math.Round(y0+cdy*u)), fmt.Sprintf("k=%d major=%d carry=%.1f:%.1f", k, m, cdx*u, cdy*u))
		}
	}
	hz_wait(next.Add(period), true)
}

func (self *TouchHandler) loop_handel_wasd_wheel() { //loop that handles the wasd mapped wheel and controls its release
	var walker wheel_walker
	var grace wheel_grace
	var hold_tx, hold_ty int32 // last held direction target, where a thumb that stopped pushing stays
	var clk hz_frame_clock
	var pend, last_frame hz_wheel_frame
	var dwell_until time.Time // a new touch stays on its landing point until then
	next_phys := time.Now()
	// emit reports a new position. Without FRAME_HZ it goes out at once (every 4 ms tick it
	// changed); with it the frame grid below sends the newest one, and the landing frame
	// goes out at once and starts the grid.
	emit := func(wm *hz_wheel_motion, f hz_wheel_frame) {
		f.ok = true
		pend, last_frame = f, f
		if wm == nil || wm.frame_hz <= 0 {
			self.wheel_send_frame(f)
			return
		}
		if !clk.on {
			self.wheel_send_frame(f)
			clk.start(time.Now(), wm.frame_hz)
		}
	}
	for {
		select {
		case <-global_close_signal:
			return
		default:
			wasd_wheel_target_x, wasd_wheel_target_y, wheel_asix_x, wheel_asix_y := self.get_wasd_now_target() //get target position
			chain, wscale := self.wheel_chain() // thumb_shape -> thumb_drift -> thumb_spring, amplitudes follow DRIFT_SCALE.WHEEL
			var wm *hz_wheel_motion
			if rt := self.hz.Load(); rt != nil {
				wm = &rt.wm
				walker.set_tau(wm.tau)
				walker.set_tail(wm.tau2, wm.mix)
				walker.path.set(wm.path, wm.lean)
				if grace.on && wm.glide {
					walker.spring.k, walker.spring.c = wm.rk, wm.rc // no key held: the thumb returns to the centre quickly
				} else {
					walker.spring.k, walker.spring.c = wm.k, wm.c
				}
			}
			zero := wheel_asix_x == 0 && wheel_asix_y == 0
			if wm != nil && !zero && self.wasd_up_down_statues[4] && self.wheel_reach > 1 {
				// this sprint push reaches a little further than the configured ring, never less
				wasd_wheel_target_x = self.wheel_init_x + int32(math.Round(float64(wasd_wheel_target_x-self.wheel_init_x)*self.wheel_reach))
				wasd_wheel_target_y = self.wheel_init_y + int32(math.Round(float64(wasd_wheel_target_y-self.wheel_init_y)*self.wheel_reach))
			}
			self.wheel_dir_x, self.wheel_dir_y = float64(wasd_wheel_target_x-self.wheel_init_x), float64(wasd_wheel_target_y-self.wheel_init_y)
			subf := wm != nil && wm.sub && wm.frame_hz > 0 // fractions change every tick, the grid sends the newest
			gate := grace.step(time.Now(), zero, self.wheel_id != -1, wm != nil && wm.grace_on() && chain && self.pm == nil, wm)
			if gate.started && hz_fx.enabled() {
				hz_fx.note("grace_start", self.wheel_id, 0, 0, fmt.Sprintf("ms=%d", grace.dur.Milliseconds()))
			}
			if gate.cancelled && hz_fx.enabled() {
				hz_fx.note("grace_cancel", self.wheel_id, 0, 0, fmt.Sprintf("after_ms=%d", time.Since(grace.since).Milliseconds()))
			}
			if gate.state == gate_glide {
				// The thumb is still down and only lifts when no direction key came back within
				// the grace, so S up then D down (a strafe flip) keeps one finger down instead
				// of lifting it between every direction. A real thumb stays where it was until
				// it lifts or pushes the next direction; RELEASE "glide" returns to the centre.
				self.wasd_wheel_released = false
				var px, py int32
				var send bool
				gtx, gty := hold_tx, hold_ty
				mode := "g=stay "
				if wm != nil && wm.glide {
					gtx, gty = self.wheel_init_x, self.wheel_init_y
					mode = "g=glide "
				}
				self.wheel_pos_last_x, self.wheel_pos_last_y, px, py, send = walker.tick(
					self.wheel_pos_last_x, self.wheel_pos_last_y, self.wheel_init_x, self.wheel_init_y,
					gtx, gty, chain, wscale)
				if send || subf {
					emit(wm, hz_wheel_frame{px: px, py: py, fx: walker.fx, fy: walker.fy, tx: gtx, ty: gty, rx: self.wheel_pos_last_x, ry: self.wheel_pos_last_y, extra: mode + walker.dbg()})
				}
			} else if gate.state == gate_lift {
				self.wasd_wheel_released = true //if the wasd target equals the wasd wheel start position the wheel counts as released
				pend.ok = false
				walker.reset()
				self.wheel_pos_last_x = self.wheel_init_x + rand_offset()
				self.wheel_pos_last_y = self.wheel_init_y + rand_offset()
				hold_tx, hold_ty = self.wheel_init_x, self.wheel_init_y
			} else {
				self.wasd_wheel_released = false
				hold_tx, hold_ty = wasd_wheel_target_x, wasd_wheel_target_y
				if self.pm == nil {
					now := time.Now()
					if wm != nil && wm.dwell > 0 && chain && !zero && self.wheel_id == -1 {
						// A real touch lands and stays on the same pixel for about 83 ms (the panel
						// holds a new contact still) before it moves. Put it down, keep it there,
						// and let the frame grid send its frames (only TOUCH_MAJOR changes).
						self.handel_wheel_action(Wheel_action_land, self.wheel_init_x, self.wheel_init_y)
						if self.wheel_id != -1 {
							self.wheel_pos_last_x, self.wheel_pos_last_y = self.wheel_land_x, self.wheel_land_y
							walker.reset()
							dwell_until = now.Add(wm.sample_dwell())
							f := hz_wheel_frame{ok: true, still: true, px: self.wheel_land_x, py: self.wheel_land_y, fx: float64(self.wheel_land_x), fy: float64(self.wheel_land_y), tx: wasd_wheel_target_x, ty: wasd_wheel_target_y, rx: self.wheel_land_x, ry: self.wheel_land_y, extra: "g=land"}
							pend, last_frame = f, f
							if wm.frame_hz > 0 {
								clk.start(now, wm.frame_hz)
							}
							if hz_fx.enabled() {
								hz_fx.note("wheel_land", self.wheel_id, self.wheel_land_x, self.wheel_land_y, fmt.Sprintf("dwell_ms=%d", dwell_until.Sub(now).Milliseconds()))
							}
						}
					}
					if now.Before(dwell_until) && self.wheel_id != -1 {
						// still on the landing point
					} else {
						// every 4 ms tick: ramp towards the target, then the thumb chain. The spring
						// has to be integrated on every tick, not only while the target changes,
						// otherwise it stalls wherever it was when the ramp arrived.
						var px, py int32
						var send bool
						self.wheel_pos_last_x, self.wheel_pos_last_y, px, py, send = walker.tick(
							self.wheel_pos_last_x, self.wheel_pos_last_y, self.wheel_init_x, self.wheel_init_y,
							wasd_wheel_target_x, wasd_wheel_target_y, chain, wscale)
						if send || subf {
							emit(wm, hz_wheel_frame{px: px, py: py, fx: walker.fx, fy: walker.fy, tx: wasd_wheel_target_x, ty: wasd_wheel_target_y, rx: self.wheel_pos_last_x, ry: self.wheel_pos_last_y, extra: "g=hold " + walker.dbg()})
						}
					}
				} else {
					shift_down := int32(0)
					if self.wasd_up_down_statues[4] {
						shift_down = int32(1)
					}
					// start := time.Now()
					move_target_x, move_target_y := self.pm.get_wheel_move_target(
						self.wheel_pos_last_x,
						self.wheel_pos_last_y,
						wheel_asix_x,
						wheel_asix_y,
						shift_down,
					)
					// logger.Debugf("move_target_x: %v, move_target_y: %v", move_target_x, move_target_y)
					// logger.Debugf("using time: %v", time.Since(start))
					if self.wheel_pos_last_x != move_target_x || self.wheel_pos_last_y != move_target_y {
						self.wheel_pos_last_x = move_target_x
						self.wheel_pos_last_y = move_target_y
						self.handel_wheel_action(Wheel_action_move, self.wheel_pos_last_x, self.wheel_pos_last_y)
					}

				}
			}
			if self.wheel_id != -1 && self.wasd_wheel_released && self.ls_wheel_released {
				if wm != nil && wm.fall && last_frame.ok {
					clk.stop()
					self.wheel_fall(last_frame, wm.frame_hz)
				}
				self.handel_wheel_action(Wheel_action_release, -1, -1) //wheel is currently down and both flags are released, so release it
			}
			// next 4 ms physics tick. The deadline is kept, so the ticks stay 4 ms apart instead
			// of 4.45 ms (Sleep overshoots on the phone), and while a stick contact is down the
			// panel frames are sent on their own 120 Hz grid in between.
			if wm == nil || wm.frame_hz <= 0 || !pend.ok || self.wheel_id == -1 {
				clk.stop()
			}
			next_phys = next_phys.Add(4 * time.Millisecond)
			if now := time.Now(); now.Sub(next_phys) > 40*time.Millisecond {
				next_phys = now.Add(4 * time.Millisecond) // stalled: do not burst to catch up
			}
			for {
				if self.wheel_id == -1 {
					clk.stop() // released meanwhile: a frame now would land a new touch
				}
				deadline, frame := next_phys, false
				if clk.on && clk.next().Before(deadline) {
					deadline, frame = clk.next(), true
				}
				hz_wait(deadline, clk.on)
				if !frame {
					break
				}
				self.wheel_send_frame(pend)
				clk.advance(time.Now())
			}
		}
	}
}

func (self *TouchHandler) quick_click(keyname string) {
	self.handel_key_up_down(keyname, DOWN, "MOUSE_WHEEL")
	time.Sleep(time.Duration(50) * time.Millisecond)
	self.handel_key_up_down(keyname, UP, "MOUSE_WHEEL")
}

func (self *TouchHandler) handel_rel_event(x int32, y int32, HWhell int32, Wheel int32) {
	if x != 0 || y != 0 {
		if self.map_on && !self.map_temporary_off {
			self.handel_view_move(x, y)
		} else {
			self.u_input_control(UInput_mouse_move, x, y)
		}
	}

	if HWhell != 0 {
		if self.map_on && !self.map_temporary_off {
			if HWhell > 0 {
				go self.quick_click("REL_HWHEEL_UP")
			} else if HWhell < 0 {
				go self.quick_click("REL_HWHEEL_DOWN")
			}
		} else {
			self.u_input_control(UInput_mouse_wheel, REL_HWHEEL, HWhell)
		}
	}
	if Wheel != 0 {
		if self.map_on && !self.map_temporary_off {
			if Wheel > 0 {
				go self.quick_click("REL_WHEEL_UP") //vertical wheel up
			} else if Wheel < 0 {
				go self.quick_click("REL_WHEEL_DOWN") //vertical wheel down
			}
		} else {
			self.u_input_control(UInput_mouse_wheel, REL_WHEEL, Wheel)
		}
	}
}

func (self *TouchHandler) execute_key_action(start time.Time, key_name string, up_down int32) {
	action, exist := self.config.Get("KEY_MAPS").CheckGet(key_name)
	if !exist {
		logger.Debugf("key[%s]\tno touch mapping", key_name)
		return
	}
	state, contains := self.key_action_state_save.Load(key_name)
	// if (up_down == UP && !contains) || (up_down == DOWN && contains) {
	// 	logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
	// 	return
	// }

	action_type := action.Get("TYPE").MustString()
	if key_name == "REL_WHEEL_DOWN" || key_name == "REL_WHEEL_UP" || key_name == "REL_HWHEEL_DOWN" || key_name == "REL_HWHEEL_UP" {
		if action_type == "PRESS" || action_type == "AUTO_FIRE" || action_type == "MULT_PRESS" {
			logger.Errorf("mouse wheel cannot use action type:%v", action_type) //second guarantee
			return
		}
	}
	defer logger.Debugf("key[%s]%s\t%v\t%v", key_name, UDF[up_down], action, time.Since(start))
	switch action_type {
	case "PRESS": //key down and up map straight to touchscreen down and up
		switch up_down {
		case DOWN:
			if contains {
				logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
				return
			}
			x, y := self.land_xy(key_name, action.Get("POS").GetIndex(0).MustFloat64()*float64(self.rel_screen_x), action.Get("POS").GetIndex(1).MustFloat64()*float64(self.rel_screen_y))
			if rt := self.hz_for(action); rt != nil && rt.hold {
				self.key_action_state_save.Store(key_name, rt.eng.hold_begin(float64(x), float64(y)))
				return
			}
			tid := self.touch_require(x, y, true)
			self.key_action_state_save.Store(key_name, tid)
			go (func() {
				// long press jitter: keep nudging the touch point randomly while held, so a long still touch is not taken for idling
				for {
					time.Sleep(time.Duration(15) * time.Millisecond)
					saved, ok := self.key_action_state_save.Load(key_name)
					if !ok || saved.(int32) != tid {
						return
					}
					// no hold jitter
				}
			})()
		case UP:
			if !contains {
				logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
				return
			}
			if hd, ok := state.(*hz_held); ok {
				hd.release()
				self.key_action_state_save.Delete(key_name)
				return
			}
			tid := state.(int32)
			self.touch_release(tid)
			self.key_action_state_save.Delete(key_name)
		}
	case "CLICK": //runs once on press only, no state is saved so down is not answered and no down arrives here
		if up_down == DOWN {
			if self.wheel_click_scrolls(key_name, action) { //the layout editor stores a placed wheel key as CLICK: with the humanizer on that scrolls
				self.scroll_key(key_name, action)
				return
			}
			go (func() {
				x, y := self.land_xy(key_name, action.Get("POS").GetIndex(0).MustFloat64()*float64(self.rel_screen_x), action.Get("POS").GetIndex(1).MustFloat64()*float64(self.rel_screen_y))
				if self.hz_for(action) != nil {
					self.tap_sync(key_name, x, y, true)
				} else {
					self.tap_legacy(x, y)
				}
			})()
		}

	case "AUTO_FIRE": //auto fire: starts on press, stops on release, keeps tapping at the configured interval
		switch up_down {
		case DOWN:
			if contains {
				logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
				return
			}
			x := int32(action.Get("POS").GetIndex(0).MustFloat64() * float64(self.rel_screen_x))
			y := int32(action.Get("POS").GetIndex(1).MustFloat64() * float64(self.rel_screen_y))
			down_time := action.Get("INTERVAL").GetIndex(0).MustInt()
			interval_time := action.Get("INTERVAL").GetIndex(1).MustInt()
			self.key_action_state_save.Store(key_name, true)
			go (func() {
				for {
					if rt := self.hz_for(action); rt != nil {
						d, iv := rt.eng.auto_fire_times(float64(down_time), float64(interval_time))
						lx, ly := self.land_xy(key_name, float64(x), float64(y))
						rt.eng.tap(key_name, float64(lx), float64(ly), hz_tap_opts{fixed_ms: d})
						time.Sleep(time.Duration(iv * float64(time.Millisecond)))
					} else {
						lx, ly := self.land_xy(key_name, float64(x), float64(y))
						tid := self.touch_require(lx, ly, true)
						time.Sleep(time.Duration(down_time) * time.Millisecond)
						self.touch_release(tid)
						time.Sleep(time.Duration(interval_time) * time.Millisecond)
					}
					if running, ok := self.key_action_state_save.Load(key_name); !ok || running == false {
						break
					}
				}
				self.key_action_state_save.Delete(key_name)
			})()
		case UP:
			if !contains {
				logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
				return
			}
			self.key_action_state_save.Store(key_name, false)
		}

	case "MULT_PRESS": //multi touch: press in order, release then release in reverse order, gives a one key scope and fire
		switch up_down {
		case DOWN:
			if contains {
				logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
				return
			}
			tid_save := make([]int32, 0)
			release_signal := make(chan bool, 16)
			self.key_action_state_save.Store(key_name, release_signal)
			if rt := self.hz_for(action); rt != nil && rt.hold {
				go (func() {
					holds := make([]*hz_held, 0)
					for i := range action.Get("POS_S").MustArray() {
						x, y := self.land_xy(fmt.Sprintf("%s#%d", key_name, i), action.Get("POS_S").GetIndex(i).GetIndex(0).MustFloat64()*float64(self.rel_screen_x), action.Get("POS_S").GetIndex(i).GetIndex(1).MustFloat64()*float64(self.rel_screen_y))
						holds = append(holds, rt.eng.hold_begin(float64(x), float64(y))) //the engine staggers the downs 8..20ms
					}
					<-release_signal
					self.key_action_state_save.Delete(key_name)
					for i := len(holds) - 1; i >= 0; i-- {
						holds[i].release()
						time.Sleep(rt.eng.stagger_pause())
					}
				})()
				return
			}
			go (func() {
				for i := range action.Get("POS_S").MustArray() {
					x, y := self.land_xy(fmt.Sprintf("%s#%d", key_name, i), action.Get("POS_S").GetIndex(i).GetIndex(0).MustFloat64()*float64(self.rel_screen_x), action.Get("POS_S").GetIndex(i).GetIndex(1).MustFloat64()*float64(self.rel_screen_y))
					tid := self.touch_require(x, y, true)
					tid_save = append(tid_save, tid)
					time.Sleep(time.Duration(8) * time.Millisecond) // 8ms interval, whether a delay is needed is still to be verified
				}
				<-release_signal
				self.key_action_state_save.Delete(key_name)
				for i := len(tid_save) - 1; i >= 0; i-- {
					self.touch_release(tid_save[i])
					time.Sleep(time.Duration(8) * time.Millisecond)
				}
			})()
		case UP:
			if !contains {
				logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
				return
			}
			state.(chan bool) <- true
			//create the channel on press and save the state
			//on release take the channel and send the signal
			//and delete the state at once
			//i.e. runs on press and waits for the release, press is ignored during this but several releases are answered //buffer size
			//after release the touch is let go, and a new press can be answered again
		}
	case "DRAG": //answers one press only, can be triggered several times at once
		if up_down == DOWN {
			go (func() {
				pos_len := len(action.Get("POS_S").MustArray())
				interval_time := action.Get("INTERVAL").GetIndex(0).MustInt()
				if rt := self.hz_for(action); rt != nil && pos_len >= 2 {
					pts := make([]hz_pt, pos_len)
					for i := range pts {
						pts[i] = hz_pt{
							action.Get("POS_S").GetIndex(i).GetIndex(0).MustFloat64() * float64(self.rel_screen_x),
							action.Get("POS_S").GetIndex(i).GetIndex(1).MustFloat64() * float64(self.rel_screen_y),
						}
					}
					legs := pos_len - 1
					rt.eng.drag(pts, float64(interval_time*legs))
					return
				}
				init_x := int32(action.Get("POS_S").GetIndex(0).GetIndex(0).MustFloat64() * float64(self.rel_screen_x))
				init_y := int32(action.Get("POS_S").GetIndex(0).GetIndex(1).MustFloat64() * float64(self.rel_screen_y))
				tid := self.touch_require(init_x, init_y, true)
				time.Sleep(time.Duration(interval_time) * time.Millisecond)
				for index := 1; index < pos_len-1; index++ {
					x := int32(action.Get("POS_S").GetIndex(index).GetIndex(0).MustFloat64()*float64(self.rel_screen_x)) + rand_offset()
					y := int32(action.Get("POS_S").GetIndex(index).GetIndex(1).MustFloat64()*float64(self.rel_screen_y)) + rand_offset()
					self.touch_move(tid, x, y, true)
					time.Sleep(time.Duration(interval_time) * time.Millisecond)
				}
				end_x := int32(action.Get("POS_S").GetIndex(pos_len-1).GetIndex(0).MustFloat64() * float64(self.rel_screen_x))
				end_y := int32(action.Get("POS_S").GetIndex(pos_len-1).GetIndex(1).MustFloat64() * float64(self.rel_screen_y))
				self.touch_move(tid, end_x, end_y, true)
				self.touch_release(tid)
			})()
		}
	case "WHEEL": //wheel heal or small eye view
		switch up_down {
		case DOWN:
			if contains {
				logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
				return
			}
			x, y := self.land_xy(key_name, action.Get("POS").GetIndex(0).MustFloat64()*float64(self.rel_screen_x), action.Get("POS").GetIndex(1).MustFloat64()*float64(self.rel_screen_y))
			self.key_action_state_save.Store(key_name, true)
			self.view_lock.Lock()
			self.view_action_select = struct{ x, y int32 }{x, y}
			if self.view_id != -1 {
				self.view_id = self.touch_release(self.view_id)
			}
			self.view_lock.Unlock()
		case UP:
			if !contains {
				logger.Errorf("key[%s]%s\tstate abnormal, dropping event", key_name, UDF[up_down])
				return
			}
			self.key_action_state_save.Delete(key_name)
			self.view_lock.Lock()
			self.view_action_select = struct{ x, y int32 }{-1, -1}
			block_view_for(action.Get("RESUME_DELAY").MustInt(75))
			if self.view_id != -1 {
				self.view_id = self.touch_release(self.view_id)
			}
			self.view_lock.Unlock()
		}
	case "SCROLL": //wheel notch or key press becomes a thumb swipe on a scrolling list, answers the press only
		if up_down == DOWN {
			self.scroll_key(key_name, action)
		}
	case "SMART_TOGGLE":
		separat := action.Get("SEPARAT").MustBool() //whether a double click is one down and up, or one key press per point
		release_mouse := action.Get("RELEASE_MOUSE").MustBool()
		execTouch := action.Get("TOUCH").MustBool()
		resume_delay := action.Get("RESUME_DELAY").MustInt(300)
		x_start := int32(action.Get("POS_S").GetIndex(0).GetIndex(0).MustFloat64()*float64(self.rel_screen_x)) + rand_offset()
		y_start := int32(action.Get("POS_S").GetIndex(0).GetIndex(1).MustFloat64()*float64(self.rel_screen_y)) + rand_offset()
		x_end := int32(action.Get("POS_S").GetIndex(1).GetIndex(0).MustFloat64()*float64(self.rel_screen_x)) + rand_offset()
		y_end := int32(action.Get("POS_S").GetIndex(1).GetIndex(1).MustFloat64()*float64(self.rel_screen_y)) + rand_offset()
		if separat { //the whole process takes two key clicks
			if up_down == DOWN {
				if !contains {
					self.key_action_state_save.Store(key_name, true)
					go (func() {
						if release_mouse {
							smart_toggle_bump()
							self.map_temporary_off = true
							self.map_switch_signal <- false
							self.view_lock.Lock()
							self.view_id = self.touch_release(self.view_id)
							self.view_lock.Unlock()
						}
						if execTouch {
							self.tap_sync("SMART_TOGGLE", x_start, y_start, false)
						}
					})()
				} else {
					self.key_action_state_save.Delete(key_name)
					go (func() {
						self.smart_toggle_close(release_mouse, execTouch, x_end, y_end, resume_delay)
					})()
				}
			}
		} else { //the whole process happens inside one key down and up
			if up_down == DOWN {
				go (func() {
					if release_mouse {
						smart_toggle_bump()
						self.map_temporary_off = true
						self.map_switch_signal <- false
						self.view_lock.Lock()
						self.view_id = self.touch_release(self.view_id)
						self.view_lock.Unlock()
					}
					if execTouch {
						self.tap_sync("SMART_TOGGLE", x_start, y_start, false)
					}
				})()
			} else {
				go (func() {
					self.smart_toggle_close(release_mouse, execTouch, x_end, y_end, resume_delay)
				})()
			}
		}
	}
}

func (self *TouchHandler) switch_map_mode() {
	self.total_move_x = 0
	self.total_move_y = 0                           //total movement reset to zero
	self.view_id = self.touch_release(self.view_id) //view id release
	self.key_action_state_save.Range(func(key, value interface{}) bool {
		self.execute_key_action(time.Now(), key.(string), UP)
		logger.Infof("released key:%s", key.(string))
		return true
	})
	self.map_on = !self.map_on            //toggle
	self.map_switch_signal <- self.map_on //send a signal to v_mouse to toggle the display
	if self.map_on {
		logger.Info("mapping [on]")
	} else {
		logger.Info("mapping [off]")
	}
}

func (self *TouchHandler) handel_key_up_down(key_name string, up_down int32, dev_name string) {
	if key_name == "" {
		return
	} // unknown keys are not handled
	if key_name == "BTN_SELECT" {
		self.BTN_SELECT_UP_DOWN = up_down
	}
	if self.BTN_SELECT_UP_DOWN == DOWN {
		if key_name == "BTN_RS" && up_down == UP {
			self.switch_map_mode()
			return
		}
	} // gamepad mapping toggle combo: press select first, then rs to switch the mapping mode

	if self.KEYBOARD_SWITCH_KEY_NAME_S[key_name] {
		if up_down == UP {
			self.switch_map_mode()
		}
		return
	}
	if self.map_on {
		if self.map_temporary_off && (key_name == "BTN_LEFT" || key_name == "BTN_RIGHT" || key_name == "BTN_MIDDLE" || key_name == "BTN_FORWARD" || key_name == "BTN_BACK") {
			if code, exist := friendly_name_2_keycode[key_name]; exist {
				self.u_input_control(UInput_key_event, int32(code), int32(up_down))
			}
		} else {
			for i := 0; i < 4; i++ {
				if self.wheel_wasd[i] == key_name {
					if up_down == DOWN {
						self.wasd_up_down_statues[i] = true
					} else if up_down == UP {
						self.wasd_up_down_statues[i] = false
					}
					if hz_fx.enabled() {
						s := self.wasd_up_down_statues
						hz_fx.note("key", int32(i), 0, 0, fmt.Sprintf("%s %s w=%d a=%d s=%d d=%d sh=%d", key_name, map[int32]string{DOWN: "down", UP: "up"}[up_down], b2i(s[0]), b2i(s[1]), b2i(s[2]), b2i(s[3]), b2i(s[4])))
					}
					return
				}
			}
			if self.wheel_shift_enable && key_name == "KEY_LEFTSHIFT" {
				if self.wheel_shift_switch_enable { //switch mode
					if up_down == DOWN {
						self.wasd_up_down_statues[4] = !self.wasd_up_down_statues[4]
					}
				} else { //long press mode
					if up_down == DOWN {
						self.wasd_up_down_statues[4] = true
					} else if up_down == UP {
						self.wasd_up_down_statues[4] = false
					}
				}
				return
			}

			if self.measure_sensitivity_mode && up_down == UP {
				if key_name == "KEY_LEFT" {
					self.handel_view_move(-1, 0)
					return
				} else if key_name == "KEY_RIGHT" {
					self.handel_view_move(1, 0)
					return
				} else if key_name == "KEY_UP" {
					self.handel_view_move(0, -1)
					return
				} else if key_name == "KEY_DOWN" {
					self.handel_view_move(0, 1)
					return
				}
			}
			self.execute_key_action(time.Now(), key_name, up_down)
		}
	} else {
		if jsconfig, exist := self.joystickInfo[dev_name]; exist {
			//if it is a gamepad, check whether a keyboard mapping is set
			if joystick_btn_map_key_name, ok := jsconfig.Get("MAP_KEYBOARD").CheckGet(key_name); ok {
				//if there is one, map to a normal key
				self.handel_key_up_down(joystick_btn_map_key_name.MustString(), up_down, dev_name+"_joystick_mapped")
			} else {
				logger.Debugf("joyStick[%s]\tkey[%s]\tno keyboard mapping", dev_name, key_name)
			}
		} else {
			if code, exist := friendly_name_2_keycode[key_name]; exist {
				//if it is a valid key, output it
				self.u_input_control(UInput_key_event, int32(code), int32(up_down))
			}
		}
	}

}

func (self *TouchHandler) handel_key_events(events []*evdev.Event, dev_type dev_type, dev_name string) {
	if jsconfig, ok := self.joystickInfo[dev_name]; ok && dev_type == type_joystick {
		for _, event := range events {
			if key_name, ok := jsconfig.Get("BTN").CheckGet(strconv.Itoa(int(event.Code))); ok {
				self.handel_key_up_down(key_name.MustString(), event.Value, dev_name)
			} else {
				logger.Debugf("joyStick[%s]\t%d\tunknown key code", dev_name, event.Code)
			}
		}
	} else {
		for _, event := range events {
			self.handel_key_up_down(GetKeyName(event.Code), event.Value, dev_name)
		}
	}
}

func (self *TouchHandler) getStick(stick_name string) (float64, float64) {
	if jsconfig, ok := self.joystickInfo[self.using_joystick_name]; ok {
		_x, _ := self.abs_last.Load(stick_name + "_X")
		_y, _ := self.abs_last.Load(stick_name + "_Y")
		x, y := _x.(float64), _y.(float64)
		deadZone_left := jsconfig.Get("DEADZONE").Get(stick_name).GetIndex(0).MustFloat64()
		deadZone_right := jsconfig.Get("DEADZONE").Get(stick_name).GetIndex(1).MustFloat64()
		if deadZone_left < x && x < deadZone_right && deadZone_left < y && y < deadZone_right {
			return 0.5, 0.5
		} else {
			return x, y
		}
	} else {
		return 0.5, 0.5
	}
}

func (self *TouchHandler) handel_abs_events(events []*evdev.Event, dev_type dev_type, dev_name string) {
	LS_MOVED := false
	var ls_target_x int32
	var ls_target_y int32
	for _, event := range events {
		if dev_type == type_joystick {
			if jsconfig, ok := self.joystickInfo[dev_name]; ok {
				abs_info := jsconfig.Get("ABS").Get(strconv.Itoa(int(event.Code)))
				name := abs_info.Get("name").MustString("")
				abs_mini := int32(abs_info.Get("range").GetIndex(0).MustInt())
				abs_max := int32(abs_info.Get("range").GetIndex(1).MustInt())
				formatted_value := float64(event.Value-abs_mini) / float64(abs_max-abs_mini)
				_last_value, _ := self.abs_last.Load(name)
				last_value := _last_value.(float64)
				if name == "HAT0X" || name == "HAT0Y" {
					down_up_key := fmt.Sprintf("%s_%s", strconv.FormatFloat(last_value, 'f', 1, 64), strconv.FormatFloat(formatted_value, 'f', 1, 64))
					self.abs_last.Store(name, formatted_value)
					direction := HAT_D_U[down_up_key][0]
					up_down := HAT_D_U[down_up_key][1]
					translated_name := HAT0_KEY_NAME[name][direction]
					self.handel_key_up_down(translated_name, up_down, dev_name)
				} else if name == "LT" || name == "RT" {
					for i := 0; i < 6; i++ {
						if last_value < float64(i)/5 && formatted_value >= float64(i)/5 {
							translated_name := fmt.Sprintf("%s_%d", name, i)
							self.handel_key_up_down("BTN_"+translated_name, DOWN, dev_name)
							if i == 1 {
								self.handel_key_up_down("BTN_"+name, DOWN, dev_name)
							}
						} else if last_value >= float64(i)/5 && formatted_value < float64(i)/5 {
							translated_name := fmt.Sprintf("%s_%d", name, i)
							self.handel_key_up_down("BTN_"+translated_name, UP, dev_name)
							if i == 1 {
								self.handel_key_up_down("BTN_"+name, UP, dev_name)
							}
						}
					}
					self.abs_last.Store(name, formatted_value)
				} else { //must be a stick
					if self.using_joystick_name != dev_name {
						self.using_joystick_name = dev_name
					}
					// self.abs_last_set(name, formatted_value)
					self.abs_last.Store(name, formatted_value)
					//right stick controls the view, only the value is changed here, a separate thread handles it
					//left stick controls the wheel and works together with WASD, handled here
					if (name == "LS_X" || name == "LS_Y") && self.map_on {
						ls_x, ls_y := self.getStick("LS")
						if ls_x == 0.5 && ls_y == 0.5 {
							if self.ls_wheel_released == false {
								self.ls_wheel_released = true
							}
						} else {
							self.ls_wheel_released = false
							wheel_range := self.wheel_range
							if self.wheel_shift_enable {
								wheel_range = self.wheel_shift_range
							}
							ls_target_x = self.wheel_init_x + int32(float64(wheel_range)*2*(ls_x-0.5)) //note that X and Y are swapped here
							ls_target_y = self.wheel_init_y + int32(float64(wheel_range)*2*(ls_y-0.5))
							LS_MOVED = true
						}
					}
				}
			} else {
				logger.Warnf("%v config not found", dev_name)
			}
		} else if dev_type == type_motion_sensors {
			// gamepad lying flat on the desk, USB-C port pointing forward
			// left is x positive
			// down is y positive
			// forward is z positive

			//gyroscope: gravity components on each axis, tells the gamepad pose in 3D space
			// AbsoluteX gravity component on the x axis
			// AbsoluteY gravity component on the y axis
			// AbsoluteZ gravity component on the z axis

			//angular velocity, left hand rule: grip the axis with the thumb along the positive direction, rotation along the curled fingers is positive
			// AbsoluteRX pitch, left is x positive
			// AbsoluteRY yaw, down is y positive
			// AbsoluteRZ roll, forward is z positive

			// testType := uint16(evdev.AbsoluteX)
			// if event.Code == testType {
			// harfLen := 30
			// fmt.Print(strings.Repeat("=", harfLen+int(float64(harfLen*int(event.Value))/32768)) + "|" + strings.Repeat("=", harfLen-int(float64(harfLen*int(event.Value))/32768)) + fmt.Sprintf("(%d,%d)", global_motion_sensors_range[dev_name][event.Code][0], global_motion_sensors_range[dev_name][event.Code][1]) + "\r")
			// }

		}

	}
	if LS_MOVED {
		self.handel_wheel_action(Wheel_action_move, ls_target_x, ls_target_y)
	}
}

func (self *TouchHandler) mix_touch(touch_events chan *event_pack) {
	id_2_vid := make([]int32, 10) //mapping from hardware ID to virtual ID
	var last_id int32 = 0
	pos_s := make([][]int32, 10)
	for i := 0; i < 10; i++ {
		pos_s[i] = make([]int32, 2)
	}
	id_statuses := make([]bool, 10)
	for i := 0; i < 10; i++ {
		id_statuses[i] = false
	}

	translate_xy := func(x, y int32) (int32, int32) { //convert the eventX coordinate system to the standard coordinate system according to device orientation
		switch global_device_orientation { //
		case 0: //normal
			return x, y
		case 1: //left side down
			return y, 0x7ffffffe - x
		case 2: //up side down
			return 0x7ffffffe - x, 0x7ffffffe - y
		case 3: //right side down
			return 0x7ffffffe - y, x
		default:
			return x, y
		}
	}

	for {
		copy_pos_s := make([][]int32, 10)
		copy(copy_pos_s, pos_s)
		copy_id_statuses := make([]bool, 10)
		copy(copy_id_statuses, id_statuses)
		select {
		case <-global_close_signal:
			return
		case event_pack := <-touch_events:
			for _, event := range event_pack.events {
				switch event.Code {
				case ABS_MT_POSITION_X:
					pos_s[last_id] = []int32{event.Value, pos_s[last_id][1]}
				case ABS_MT_POSITION_Y:
					pos_s[last_id] = []int32{pos_s[last_id][0], event.Value}
				case ABS_MT_TRACKING_ID:
					if event.Value == -1 {
						id_statuses[last_id] = false
					} else {
						id_statuses[last_id] = true
					}
				case ABS_MT_SLOT:
					last_id = event.Value
				}
			}
			for i := 0; i < 10; i++ {
				if copy_id_statuses[i] != id_statuses[i] {
					if id_statuses[i] { //false -> true request
						x, y := translate_xy(pos_s[i][0], pos_s[i][1])
						id_2_vid[i] = self.touch_require(x, y, false)
						logger.Debugf("mixTouch\trequire\t[%d] translate_xy(%d,%d) => (%d,%d)", i, pos_s[i][0], pos_s[i][1], x, y)
					} else {
						self.touch_release(id_2_vid[i])
						logger.Debugf("mixTouch\trelease\t[%d] ", i)
					}
				} else {
					if pos_s[i][0] != copy_pos_s[i][0] || pos_s[i][1] != copy_pos_s[i][1] {
						x, y := translate_xy(pos_s[i][0], pos_s[i][1])
						self.touch_move(id_2_vid[i], x, y, false)
						logger.Debugf("mixTouch\tmove\t[%d] translate_xy(%d,%d) => (%d,%d)", i, pos_s[i][0], pos_s[i][1], x, y)
					}
				}
			}

		}
	}
}

func (self *TouchHandler) handel_event() {
	for {
		key_events := make([]*evdev.Event, 0)
		abs_events := make([]*evdev.Event, 0)
		var x int32 = 0
		var y int32 = 0
		var HWhell int32 = 0
		var Wheel int32 = 0
		select {
		case <-global_close_signal:
			return
		case event_pack := <-self.events:
			for _, event := range event_pack.events {
				switch event.Type {
				case evdev.EventKey:
					key_events = append(key_events, event)
				case evdev.EventAbsolute:
					abs_events = append(abs_events, event)
				case evdev.EventRelative:
					switch event.Code {
					case uint16(evdev.RelativeX):
						x = event.Value
					case uint16(evdev.RelativeY):
						y = event.Value
					case uint16(evdev.RelativeHWheel):
						HWhell = event.Value
					case uint16(evdev.RelativeWheel):
						Wheel = event.Value
					}
				}
			}
			// var perfPoint time.Time
			if x != 0 || y != 0 || HWhell != 0 || Wheel != 0 {
				// perfPoint = time.Now()
				self.handel_rel_event(x, y, HWhell, Wheel)
				// logger.Debugf("rel_event\t%v \n", time.Since(perfPoint))
			}
			if len(key_events) != 0 {
				// perfPoint = time.Now()
				self.handel_key_events(key_events, event_pack.dev_type, event_pack.dev_name)
				// logger.Debugf("key_events\t%v \n", time.Since(perfPoint))
			}
			if len(abs_events) != 0 {
				// perfPoint = time.Now()
				self.handel_abs_events(abs_events, event_pack.dev_type, event_pack.dev_name)
				// logger.Debugf("abs_events\t%v \n", time.Since(perfPoint))
			}
			// logger.Debugf("event pack:%v", event_pack)
		}
	}
}
