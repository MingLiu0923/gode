//go:build ignore

// Check that each native editor window owns its initial keyboard focus.
// Run on macOS with python3 scripts/go-macos.py run scripts/check-macos-focus.go.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyProhibited)
	const windows = 3
	focused := 0
	mygo.App.WhenReady(func() {
		for i := range windows {
			w := mygo.NewWindow(mygo.WindowOptions{
				Title:         "Focus check",
				Hidden:        true,
				TitleBarStyle: mygo.TitleBarHidden,
				Content:       ui.View(func(c *ui.Context) { ui.Text(c, "Focus check") }),
			})
			win := objc.ID(w.NativeHandle())
			first := win.Send(objc.RegisterName("firstResponder"))
			if first == 0 || first.Class() != objc.GetClass("MyGoSurfaceView") ||
				first.Send(objc.RegisterName("window")) != win {
				fmt.Fprintf(os.Stderr, "window %d did not focus its own surface\n", i+1)
				continue
			}
			focused++
		}
		mygo.App.Quit()
	})
	time.AfterFunc(10*time.Second, func() { panic("focus check timed out") })
	if err := mygo.App.Run(); err != nil {
		panic(err)
	}
	if focused != windows {
		fmt.Fprintf(os.Stderr, "%d of %d windows focused their own surfaces\n", focused, windows)
		os.Exit(1)
	}
	fmt.Println("All three windows focused their own surfaces.")
}
