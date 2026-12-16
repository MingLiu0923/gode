// Manual desktop integration check. Launch after building this command.
// A loopback-only test endpoint records any unexpected HTTP request.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gode/internal/pluginweb"
)

type pages struct{ server string }

func (p pages) Entry() string { return "ui/index.html" }
func (p pages) Lookup(name string) (string, string, bool) {
	switch name {
	case "ui/index.html":
		return `<!doctype html><meta charset="utf-8"><body>Isolated view<input id="draft"><script src="/_gode/bridge.js"></script><script src="` + p.server + `/remote.js"></script><script src="local.js"></script>`, "text/html; charset=utf-8", true
	case "ui/local.js":
		return `let previous=localStorage.getItem('origin');
localStorage.setItem('origin',location.host);
gode.subscribe(async state=>{
 if (state.busy) return;
 const label=state.data.label;
 if(state.revision===0){
  let external=false,foreign=false;
  try{external=(await fetch('` + p.server + `/state')).ok}catch{}
  try{foreign=(await fetch(state.data.other+'/_gode/state')).ok}catch{}
  const accepted=await gode.postMessage({label,origin:location.host,previous,external,foreign,script:!!window.loaded});
  if(!accepted)document.title='rejected';
 }else if(state.revision===1&&state.dark&&label){
  gode.setViewState({pane:label,scale:2});
  await gode.postMessage({label,origin:location.host,done:true});
 }else if(state.revision===2&&label){
  const previous = gode.postMessage({label,origin:location.host,restored:state.viewState?.pane===label&&state.viewState?.scale===2});
  const field = document.querySelector("#draft");
  field.value = "临时输入 " + label;
  field.dispatchEvent(new Event("input", {bubbles:true}));
  await previous;
 }else if(state.revision===3&&label){
  const retained = document.querySelector("#draft").value === "临时输入 " + label;
  gode.setDraft(false);
  await gode.postMessage({label,origin:location.host,retained});
 }
});`, "text/javascript", true
	}
	return "", "", false
}

type notice struct {
	label string
	data  json.RawMessage
}

func main() {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, "window.loaded=true;")
	}))
	defer srv.Close()
	events := make(chan notice, 16)
	var passed atomic.Bool
	mygo.App.WhenReady(func() {
		if !pluginweb.Available() {
			panic("no verified WebView backend")
		}
		var views []*pluginweb.Page
		var hidden *pluginweb.Page
		var skipped chan struct{}
		var frames atomic.Uint32
		win := mygo.NewWindow(mygo.WindowOptions{Width: 480, Height: 200, Title: "Gode · Offline page verification", Content: ui.View(func(c *ui.Context) {
			frames.Add(1)
			ui.Row(c).Fill().Children(func() {
				for _, v := range views {
					if v == hidden {
						if skipped != nil {
							close(skipped)
							skipped = nil
						}
						continue
					}
					ui.WebView(c, v.View).Grow(1).FillHeight()
				}
			})
		})})
		var run func(int)
		seenOrigins := map[string]bool{}
		run = func(round int) {
			started := time.Now()
			byName := map[string]*pluginweb.Page{}
			memory := map[string]*pluginweb.ViewMemory{}
			draftChanges := make(chan struct{}, 1)
			for _, name := range []string{"left", "right"} {
				page, err := pluginweb.New(win, pages{srv.URL}, func() bool { return true }, func(_ context.Context, msg pluginweb.Message) bool {
					events <- notice{name, msg.Payload}
					return true
				}, func() { panic("local page failed") })
				if err != nil {
					panic(err)
				}
				if seenOrigins[page.Origin()] {
					panic("origin reused across lifetimes")
				}
				seenOrigins[page.Origin()] = true
				views = append(views, page)
				byName[name] = page
				memory[name] = &pluginweb.ViewMemory{DraftChanged: func() {
					select {
					case draftChanges <- struct{}{}:
					default:
					}
				}}
			}
			for name, page := range byName {
				other := "left"
				if name == "left" {
					other = "right"
				}
				data, _ := json.Marshal(map[string]string{"label": name, "other": byName[other].Origin()})
				if err := page.Start(pluginweb.State{ViewVersion: 1, Data: data, Memory: memory[name]}, true); err != nil {
					panic(err)
				}
			}
			win.Update(func() {})
			go func() {
				origins := map[string]string{}
				done := map[string]bool{}
				timeout := time.NewTimer(15 * time.Second)
				defer timeout.Stop()
				for len(done) != 2 {
					select {
					case event := <-events:
						fmt.Println(event.label, string(event.data))
						var result struct {
							Label, Origin                   string
							Previous                        *string
							External, Foreign, Script, Done bool
						}
						if json.Unmarshal(event.data, &result) != nil || result.Label != event.label || result.Origin == "" || result.Previous != nil || result.External || result.Foreign || result.Script {
							panic("invalid page isolation")
						}
						if result.Done {
							if origins[event.label] != result.Origin {
								panic("origin changed")
							}
							done[event.label] = true
							continue
						}
						origins[event.label] = result.Origin
						win.Update(func() {
							data, _ := json.Marshal(map[string]string{"label": event.label})
							byName[event.label].Update(pluginweb.State{ViewVersion: 1, Revision: 1, Dark: true, Data: data, Memory: memory[event.label]}, true)
						})
					case <-timeout.C:
						fmt.Fprintln(os.Stderr, "timeout", origins, done, "unexpected network requests", requests.Load())
						os.Exit(2)
					}
				}
				if origins["left"] == origins["right"] || requests.Load() != 0 {
					panic("isolation or offline check failed")
				}
				for _, name := range []string{"left", "right"} {
					data, _ := json.Marshal(map[string]string{"label": name})
					// A page still posting its previous event may reject the first
					// reload. Never proceed until this page itself reports clean.
					for attempt := 0; ; attempt++ {
						if attempt == 3 {
							panic("page did not acknowledge clean input")
						}
						ready := memory[name].BeginReload()
						win.Update(func() {
							byName[name].Update(pluginweb.State{ViewVersion: 1, Revision: 1, Memory: memory[name], Reloading: true, Data: data}, false)
						})
						select {
						case ok := <-ready:
							if ok {
								goto confirmed
							}
						case <-timeout.C:
							panic("page input acknowledgement timed out")
						}
						win.Update(func() {
							byName[name].Update(pluginweb.State{ViewVersion: 1, Revision: 1, Memory: memory[name], Data: data}, true)
						})
						time.Sleep(50 * time.Millisecond)
					}
				confirmed:
					win.Update(func() {
						byName[name].Update(pluginweb.State{ViewVersion: 1, Revision: 2, Memory: memory[name], Data: data}, true)
					})
					select {
					case event := <-events:
						var r struct{ Restored bool }
						if event.label != name || json.Unmarshal(event.data, &r) != nil || !r.Restored {
							panic("viewport was lost or crossed views")
						}
					case <-timeout.C:
						panic("viewport restore timed out")
					}
					for !memory[name].Dirty() {
						select {
						case <-draftChanges:
						case <-timeout.C:
							panic("page input did not reach draft barrier")
						}
					}
					// Remove this page from a real frame, then restore the same
					// DOM. The field value never goes through the Go bridge.
					frame := make(chan struct{})
					before := frames.Load()
					win.Update(func() {
						hidden, skipped = byName[name], frame
						hidden.Suspend()
					})
					// MyGo holds redraws for an occluded window. Ask the test
					// window to render its pending frame in memory once. Still
					// require the view callback to actually omit this pane.
					redraw := time.After(250 * time.Millisecond)
				waitFrame:
					for {
						select {
						case <-frame:
							break waitFrame
						case <-redraw:
							fmt.Printf("Rendering delayed frame for %s (visible=%t, minimized=%t)\n", name, win.IsVisible(), win.IsMinimized())
							if _, err := win.CapturePage(); err != nil {
								panic(err)
							}
							redraw = nil
						case <-timeout.C:
							panic(fmt.Sprintf("no hidden frame for %s: %d -> %d, visible=%t, minimized=%t", name, before, frames.Load(), win.IsVisible(), win.IsMinimized()))
						}
					}
					win.Update(func() {
						hidden = nil
						byName[name].Update(pluginweb.State{ViewVersion: 1, Revision: 3, Memory: memory[name], Data: data}, true)
					})
					select {
					case event := <-events:
						var r struct {
							Origin   string
							Retained bool
						}
						if event.label != name || json.Unmarshal(event.data, &r) != nil || !r.Retained || r.Origin != origins[name] {
							panic("hidden pane lost input or changed origin")
						}
					case <-timeout.C:
						panic("hidden draft did not resume")
					}
				}
				win.Update(func() {
					for _, p := range views {
						p.Close()
						if !p.View.IsDestroyed() {
							panic("view leaked")
						}
					}
					views = nil
					fmt.Printf("Round %d mounted, delivered and retired both pages in %v\n", round, time.Since(started))
					if round < 4 {
						win.Update(func() { run(round + 1) })
						return
					}
					passed.Store(true)
					mygo.App.Quit()
				})
			}()
		}
		run(1)
	})
	if err := mygo.App.Run(); err != nil || !passed.Load() {
		panic("desktop check failed")
	}
	fmt.Println("PASS: two isolated pages, actual POST bodies, targeted refresh, reload handshake, per-pane view state, hidden draft input, no remote script or HTTP, destroyed both views")
}
