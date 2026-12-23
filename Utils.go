package main

import (
	"math/rand"
	"time"
)

const (
	letterBytes = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

func randStringBytes(n int) string {
	rand.Seed(time.Now().UnixNano())

	b := make([]byte, n)
	for i := range b {
		b[i] = letterBytes[rand.Int63()%int64(len(letterBytes))]
	}

	return string(b)
}

func randIntegerNum(n int) int {
	rand.Seed(time.Now().UnixNano())
	return rand.Intn(n)
}

func randUInt16Num(n int) uint16 {
	rand.Seed(time.Now().UnixNano())
	return uint16(rand.Intn(n))
}

func getRandomShift() int32 {
	rand.Seed(time.Now().UnixNano())
	//rand(max - min) - min, Range: [min, max]
	return rand.Int31n(40) - 20 //[-20, 20]
}

// createScreenScaler factory: builds the coordinate mapper (integer math only)
// Parameters: device width and height, screen width and height (any unit, only the ratio matters)
// Returns: mapping function func(x, y int32) (int32, int32)

func createScreenScaler(deviceW, deviceH, screenW, screenH int32) func(int32, int32) (int32, int32) {
	// Convert to int64 to avoid overflow in the intermediate products
	wd := int64(deviceW)
	hd := int64(deviceH)
	ws := int64(screenW)
	hs := int64(screenH)
	max := int64(0x7FFFFFFE)
	// Compare device aspect ratio (wd/hd) with screen aspect ratio (ws/hs)
	// Cross multiplication avoids floats: wd*hs against ws*hd
	left := wd * hs  // device ratio numerator
	right := ws * hd // screen ratio numerator

	// Same ratio: return the identity mapping
	if left == right {
		return func(x, y int32) (int32, int32) {
			return x, y
		}
	}

	// Screen is wider: left < right -> pillarbox (black bars left and right)
	if left < right {
		// Precomputed constants
		// X_screen = [ max * (right - left) + 2 * X_dev * left ] / (2 * right)
		// Y_screen = Y_dev
		numOffset := max * (right - left) // constant part of the numerator
		denom := 2 * right                // denominator

		return func(x, y int32) (int32, int32) {
			// computed in int64
			x64 := int64(x)
			num := numOffset + 2*x64*left
			// Round to nearest (add half the denominator before dividing)
			result := (num + denom/2) / denom
			// Clamp to [0, max]
			if result < 0 {
				result = 0
			} else if result > max {
				result = max
			}
			return int32(result), y // Y unchanged
		}
	}

	// Device is wider: left > right -> letterbox (black bars top and bottom)
	// Y_screen = [ max * (left - right) + 2 * Y_dev * right ] / (2 * left)
	// X_screen = X_dev
	numOffset := max * (left - right)
	denom := 2 * left
	return func(x, y int32) (int32, int32) {
		y64 := int64(y)
		num := numOffset + 2*y64*right
		result := (num + denom/2) / denom
		if result < 0 {
			result = 0
		} else if result > max {
			result = max
		}
		return x, int32(result)
	}
}

func rotateAbsoluteXY(x, y int32) (int32, int32) { //rotate coordinates according to orientation
	switch global_device_orientation {
	case 0:
		return x, y
	case 1:
		return 0x7ffffffe - y, x
	case 2:
		return 0x7ffffffe - x, 0x7ffffffe - y
	case 3:
		return y, 0x7ffffffe - x
	default:
		return x, y
	}
}
