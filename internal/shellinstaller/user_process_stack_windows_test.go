//go:build windows

package shellinstaller

import (
	"testing"

	"golang.org/x/sys/windows"
)

// The stack of a goroutine moves when it grows. Windows then wrote the job
// limits to the old stack, and userWindowsJob read zeros and refused a correct
// job (#6669). That takes one exact stack depth, so this tries every depth a
// fresh goroutine can start the call at, one word apart.
func TestUserWindowsJobAtEveryStackDepth(t *testing.T) {
	budget := DefaultUserUnitLimits()
	for frames := 8; frames < 256; frames++ {
		for wide := range 8 {
			result := make(chan error)
			go func() {
				var err error
				userWindowsNarrowFrames(frames-wide, wide, func() {
					var job windows.Handle
					if job, err = userWindowsJob(budget); err == nil {
						err = windows.CloseHandle(job)
					}
				})
				result <- err
			}()
			if err := <-result; err != nil {
				t.Errorf("%d frames, %d of them wide: %v", frames, wide, err)
			}
		}
	}
}

// The frames of these two functions differ by one stack alignment unit, so
// trading one for the other moves the depth by that unit.
//
//go:noinline
func userWindowsNarrowFrames(narrow, wide int, call func()) byte {
	var pad [24]byte
	pad[narrow%len(pad)] = 1
	if narrow > 0 {
		return userWindowsNarrowFrames(narrow-1, wide, call) + pad[0]
	}
	return userWindowsWideFrames(wide, call) + pad[0]
}

//go:noinline
func userWindowsWideFrames(wide int, call func()) byte {
	var pad [40]byte
	pad[wide%len(pad)] = 1
	if wide > 0 {
		return userWindowsWideFrames(wide-1, call) + pad[0]
	}
	call()
	return pad[0]
}
