package ui

import (
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gode/internal/plugins"
	"gode/internal/theme"
	"gode/pkg/godeplugin"
)

// Set GODE_TEST_ATLASSIAN_DIR to the unpacked plugin to test real stdio
// framing, UI navigation and persistence against a loopback-only fixture.
func TestAtlassianWorkbenchRPC(t *testing.T) {
	dir := os.Getenv("GODE_TEST_ATLASSIAN_DIR")
	if dir == "" {
		t.Skip("set GODE_TEST_ATLASSIAN_DIR to the unpacked Atlassian plugin")
	}
	var jira, hours, spaces, search atomic.Int32
	today := time.Now()
	date := func(n int) string { return today.AddDate(0, 0, n).Format(time.DateOnly) }
	const key = "YAAS-24710"
	const title = "7shifts 角色与部门同步"
	const pageTitle = "7shifts 同步技术方案"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/3/search/jql":
			var params struct {
				Fields             []string
				NextPageToken, JQL string
			}
			if err := json.NewDecoder(r.Body).Decode(&params); err != nil {
				t.Error(err)
			}
			if strings.Contains(strings.Join(params.Fields, ","), "timeoriginalestimate") {
				hours.Add(1)
				fmt.Fprintf(w, `{"issues":[{"key":"YAAS-24710","fields":{"summary":"7shifts 角色与部门同步","customfield_10015":"%s","duedate":"%s","timeoriginalestimate":27000,"status":{"name":"进行中","statusCategory":{"key":"indeterminate"}}}}],"isLast":true}`, date(0), date(1))
				return
			}
			jira.Add(1)
			if strings.Contains(params.JQL, `status in ("进行中")`) && strings.Contains(params.JQL, `priority in ("P1")`) {
				fmt.Fprintf(w, `{"issues":[{"key":"YAAS-24710","fields":{"summary":"7shifts 角色与部门同步","status":{"name":"进行中","statusCategory":{"key":"indeterminate"}},"issuetype":{"name":"子任务"},"priority":{"name":"P1"},"assignee":{"accountId":"self","displayName":"张川"},"duedate":"%s","timeestimate":14400}}],"isLast":true}`, date(1))
				return
			}
			if params.NextPageToken != "" {
				if params.NextPageToken != "second" {
					t.Errorf("bad cursor %q", params.NextPageToken)
				}
				io.WriteString(w, `{"issues":[{"key":"OPS-8","fields":{"summary":"第二页任务","status":{"name":"待办"}}}],"isLast":true}`)
				return
			}
			fmt.Fprintf(w, `{"issues":[
   {"key":"YAAS-24682","fields":{"summary":"修复跨门店排班重复写入","status":{"name":"待测试","statusCategory":{"key":"indeterminate"}},"issuetype":{"name":"缺陷"},"priority":{"name":"P1"},"assignee":{"accountId":"abc","displayName":"林晓"},"duedate":"%s","timeestimate":3600}},
   {"key":"YAAS-24710","fields":{"summary":"7shifts 角色与部门同步","status":{"name":"进行中","statusCategory":{"key":"indeterminate"}},"issuetype":{"name":"子任务"},"priority":{"name":"P1"},"assignee":{"accountId":"self","displayName":"张川"},"duedate":"%s","timeestimate":14400}},
   {"key":"YAAS-24869","fields":{"summary":"补齐同步失败原因","status":{"name":"进行中","statusCategory":{"key":"indeterminate"}},"issuetype":{"name":"缺陷"},"priority":{"name":"P2"},"duedate":"%s","timeestimate":21600}},
   {"key":"YAAS-24953","fields":{"summary":"批量导入时保留原始时区","status":{"name":"待发布","statusCategory":{"key":"new"}},"issuetype":{"name":"任务"},"priority":{"name":"P2"},"duedate":"%s"}},
   {"key":"YAAS-24912","fields":{"summary":"排班接口联调","status":{"name":"待办"},"priority":{"name":"P2"},"issuetype":{"name":"子任务"},"duedate":"%s","timeestimate":28800}},
   {"key":"YAAS-24952","fields":{"summary":"发布前验收","status":{"name":"待办"},"priority":{"name":"P2"},"issuetype":{"name":"子任务"},"duedate":"%s","timeestimate":12600}}
   ],"nextPageToken":"second","isLast":false}`, date(-3), date(1), date(2), date(0), date(3), date(4))
		case "/rest/api/3/issue/YAAS-24710":
			fmt.Fprintf(w, `{"key":"YAAS-24710","fields":{"summary":"7shifts 角色与部门同步","status":{"name":"进行中","statusCategory":{"key":"indeterminate"}},"priority":{"name":"P1"},"issuetype":{"name":"子任务"},"assignee":{"displayName":"张川"},"reporter":{"displayName":"林晓"},"timeoriginalestimate":27000,"timeestimate":14400,"timespent":12600,"customfield_10020":[{"state":"active","name":"Sprint 26.12"}],"customfield_10015":"%s","duedate":"%s","description":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"门店调整员工角色或部门后，7shifts 仍可能保留旧的归属关系。同步时只提交有变化的记录，保留未变更的排班设置。"}]},{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"验收条件"}]},{"type":"taskList","content":[{"type":"taskItem","attrs":{"state":"DONE"},"content":[{"type":"text","text":"能识别角色和部门的新增、移除及调整"}]},{"type":"taskItem","attrs":{"state":"TODO"},"content":[{"type":"text","text":"完成多门店场景的回归测试"}]}]}]},"comment":{"comments":[{"id":"1","author":{"displayName":"林晓"},"body":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"部门调整和角色移除已验证，下一步检查重复同步。"}]}]}}]}}}`, date(0), date(1))
		case "/rest/api/3/issue/YAAS-24710/remotelink":
			io.WriteString(w, `[{"object":{"title":"7shifts 同步技术方案","url":"https://example.atlassian.net/wiki/spaces/ENG/pages/82/design"}},{"object":{"title":"同步失败排查手册","url":"https://example.atlassian.net/wiki/spaces/ENG/pages/83/guide"}}]`)
		case "/wiki/api/v2/pages/82":
			io.WriteString(w, `{"id":"82","title":"7shifts 同步技术方案","version":{"number":3,"createdAt":"2026-12-14T09:20:00Z"},"body":{"atlas_doc_format":{"value":"{\"type\":\"doc\",\"content\":[{\"type\":\"heading\",\"attrs\":{\"level\":2},\"content\":[{\"type\":\"text\",\"text\":\"方案概述\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"当门店修改员工的角色或所属部门时，Harbor 会对比本地与 7shifts 的当前记录，只同步有变化的关系。\"}]},{\"type\":\"heading\",\"attrs\":{\"level\":2},\"content\":[{\"type\":\"text\",\"text\":\"同步流程\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"以门店编号和员工编号建立唯一索引，分别比较角色与部门。\"}]},{\"type\":\"heading\",\"attrs\":{\"level\":2},\"content\":[{\"type\":\"text\",\"text\":\"异常与重试\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"只重试失败记录，避免重复写入。\"}]}]}"}}}`)
		case "/wiki/api/v2/pages/83":
			io.WriteString(w, `{"id":"83","title":"同步失败排查手册","version":{"number":5,"createdAt":"2026-12-13T09:20:00Z"},"body":{"atlas_doc_format":{"value":"{\"type\":\"doc\",\"content\":[{\"type\":\"heading\",\"attrs\":{\"level\":2},\"content\":[{\"type\":\"text\",\"text\":\"定位同步请求\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"根据门店编号定位失败批次，检查员工的角色和部门是否存在。\"}]},{\"type\":\"heading\",\"attrs\":{\"level\":2},\"content\":[{\"type\":\"text\",\"text\":\"核对重试结果\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"只重试失败的员工记录，确认已成功的记录没有重复写入。\"}]}]}"}}}`)
		case "/wiki/api/v2/pages/82/children", "/wiki/api/v2/pages/82/attachments", "/wiki/api/v2/pages/83/children", "/wiki/api/v2/pages/83/attachments":
			io.WriteString(w, `{"results":[]}`)
		case "/wiki/api/v2/spaces":
			spaces.Add(1)
			io.WriteString(w, `{"results":[{"id":"44","key":"ENG","name":"后端研发"},{"id":"45","key":"PRD","name":"产品设计"}]}`)
		case "/wiki/api/v2/spaces/44/pages":
			io.WriteString(w, `{"results":[{"id":"82","title":"7shifts 同步技术方案"},{"id":"83","title":"同步失败排查手册"}]}`)
		case "/wiki/rest/api/search":
			search.Add(1)
			if cql := r.URL.Query().Get("cql"); !strings.Contains(cql, `space in ("ENG")`) || !strings.Contains(cql, `text ~ "同步"`) {
				t.Errorf("unscoped search: %s", cql)
			}
			io.WriteString(w, `{"results":[{"content":{"id":"82","title":"7shifts 同步技术方案","space":{"id":"44","key":"ENG","name":"后端研发"},"history":{"createdBy":{"accountId":"abc","displayName":"林晓"}}},"lastModified":"2026-12-14T12:30:00Z","breadcrumbs":[{"label":"排班服务"}]},{"content":{"id":"83","title":"同步失败排查手册"},"lastModified":"2026-12-13"}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a, tt := newRailTestApp(t)
	a.closePlugins()
	a.cfg.ThemeMode = string(theme.Dark)
	tt.SetDark(true)
	t.Setenv("GODE_TEST_CLOUD_TOKEN", "local-fixture")
	const id = "gode.atlassian"
	a.cfg.Plugins.Configs[id] = map[string]string{"authMode": "api_token", "siteURL": srv.URL, "email": "test@example.invalid"}
	a.cfg.Plugins.SecretRefs[id] = map[string]string{"apiToken": "$GODE_TEST_CLOUD_TOKEN"}
	a.syncPluginConfigSnapshot()
	events := make(chan func(), 128)
	a.testPostUIHook = func(fn func()) { events <- fn }
	// Model an unchanged v1 installation, including the absence of a v2
	// approval record. Raw development folders now need per-window consent.
	installed := t.TempDir()
	if err := os.CopyFS(filepath.Join(installed, id), os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	a.plugins.mgr = plugins.NewManager(plugins.ManagerOptions{
		UserPluginsDir: installed, ConfigProvider: appPluginConfigProvider{st: &a.plugins}, AssetCacheDir: t.TempDir(),
		OnPersistState: func(plugin string, st godeplugin.HostPersistStateParams) {
			a.postUI(func() { a.applyPluginPersistedState(plugin, st) })
		},
	})
	a.sidebarWidth = 264
	a.sidebarTab = sidebarPlugins
	a.plugins.activeSidebarKey = id + ":atlassian.explorer"
	a.navigation.pins = []toolRef{{PluginID: id, ViewID: "atlassian.explorer"}}
	tt.SetSize(1280, 810)
	wait := func(label string, done func() bool) {
		t.Helper()
		end := time.After(8 * time.Second)
		tt.Frame()
		for !done() {
			select {
			case fn := <-events:
				fn()
				tt.Frame()
			case <-end:
				t.Fatalf("timeout waiting for %s: %v", label, tt.Texts())
			}
		}
	}
	capture := func(name string) {
		t.Helper()
		dir := os.Getenv("GODE_ATLASSIAN_SCREENSHOTS")
		if dir == "" {
			return
		}
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	active := func() *pluginSidebarViewState { return a.plugins.sidebars[id+":atlassian.explorer"] }
	loaded := func() bool { return active() != nil && active().Result != nil && !active().Loading }
	wait("Jira", func() bool { return loaded() && tt.HasText(title) })
	if jira.Load() != 1 {
		t.Fatalf("cold Jira %d", jira.Load())
	}
	railClick(t, tt, "加载更多")
	wait("second page", func() bool { return loaded() && tt.HasText("第二页任务") })
	for i := 0; i < 2; i++ {
		railClick(t, tt, "Confluence")
		wait("personal", func() bool { return loaded() && tt.HasText("最近阅读") })
		railClick(t, tt, "工时")
		wait("workload", func() bool { return loaded() && tt.HasText("本周") })
		railClick(t, tt, "Jira")
		if !loaded() || !tt.HasText("第二页任务") {
			t.Fatal("cached page lost on return")
		}
	}
	if jira.Load() != 2 || hours.Load() != 1 || spaces.Load() != 0 {
		t.Fatalf("redundant fetches: Jira=%d workload=%d spaces=%d", jira.Load(), hours.Load(), spaces.Load())
	}
	t.Logf("two return trips kept the paginated result: Jira=%d (two pages), workload=%d, spaces=%d", jira.Load(), hours.Load(), spaces.Load())
	railClick(t, tt, title)
	wait("details", func() bool { return tt.HasText("工单信息") && tt.HasText(pageTitle) })
	capture("jira")
	if !tt.HasText("Atlassian · Jira (7)") {
		t.Error("status bar is out of sync with the cached Jira tab")
	}
	railClick(t, tt, "筛选")
	railClick(t, tt, "进行中")
	railClick(t, tt, "P1")
	capture("filters")
	railClick(t, tt, "应用")
	wait("filter", loaded)
	if len(active().Result.Items) != 1 || active().Result.Items[0].ID != "jira:"+key {
		t.Fatalf("wrong filter result: %v", active().Result.Items)
	}
	capture("filtered")
	railClick(t, tt, "排序")
	if err := tt.ChooseMenuItem("截止日期"); err != nil {
		t.Fatal(err)
	}
	wait("change ordering", func() bool { return loaded() && active().Options.Sort == "end" })
	a.queryPluginSidebar(id, "atlassian.explorer", true)
	wait("manual refresh", loaded)
	railClick(t, tt, "保存视图")
	capture("save")
	railClick(t, tt, "视图名称")
	tt.Type("我的高优任务")
	railClick(t, tt, "保存")
	wait("saved preset", func() bool { return loaded() && len(active().Result.Controls.Saved) == 1 })
	railClick(t, tt, pageTitle)
	wait("wiki and backlinks", func() bool {
		return loaded() && active().Tab == "confluence" && tt.HasText("关联工单") && tt.HasText("方案概述")
	})
	railClick(t, tt, "收藏 · "+pageTitle)
	wait("favorite", func() bool { return loaded() && a.activePluginTab().View.Details.QuickAction.Primary })
	capture("confluence")
	railClick(t, tt, "空间")
	wait("space directory", func() bool { return loaded() && tt.HasText("后端研发") })
	railClick(t, tt, "固定到常用空间 · 后端研发")
	wait("pin", func() bool { return loaded() && active().Result.Items[0].QuickAction.Primary })
	railClick(t, tt, "后端研发")
	wait("expand", func() bool { return len(active().Children["space:44"]) == 2 })
	capture("spaces")
	beforeOpen := spaces.Load()
	a.openPluginDocument("gode-plugin://gode.atlassian/confluence/83", false)
	wait("details reloaded", func() bool { return loaded() && !a.activePluginTab().Loading })
	if spaces.Load() != beforeOpen {
		t.Errorf("reading history triggered another space listing: %d -> %d", beforeOpen, spaces.Load())
	}
	railClick(t, tt, "Jira")
	railClick(t, tt, "Confluence")
	if !active().Expanded["space:44"] || len(active().Children["space:44"]) != 2 {
		t.Fatal("expanded state lost")
	}
	active().Query = "同步"
	a.submitPluginQuery(active())
	wait("scoped search", func() bool { return loaded() && len(active().Result.Items) == 2 })
	capture("search")
	if search.Load() != 1 {
		t.Fatalf("search count %d", search.Load())
	}
	a.sidebarWidth = 180
	tt.Frame()
	tt.SetDark(false)
	a.cfg.ThemeMode = string(theme.Light)
	capture("narrow")
	a.sidebarWidth = 264
	tt.Frame()
	if _, ok := tt.Find(key); !ok {
		t.Fatal("missing linked issue")
	}
	a.openLinkedPluginItem(id, a.activePluginTab().View.Details.Related[0])
	tt.Frame()
	if active().Tab != "jira" || a.activePluginTab().View.TabTitle != key || !strings.Contains(strings.Join(active().Options.Facets["priority"], ","), "P1") {
		t.Fatal("backlink did not restore Jira")
	}
}
