package ui

import (
	"strings"
	"testing"
	"time"

	"gode/pkg/godeplugin"
)

func TestSidebarWorkControlsFilterAndRestorePreset(t *testing.T) {
	a, tt := newRailTestApp(t)
	dir := t.TempDir()
	railManifest(t, dir, 0)
	a.plugins.mgr.SetDevDirs([]string{dir})
	st := a.ensurePluginSidebarState("demo.plug000", "main")
	a.plugins.activeSidebarKey = "demo.plug000:main"
	st.Tab = "tickets"
	st.LoadedOnce = true
	st.FilterID = "mine"
	st.Result = &godeplugin.ViewQueryResult{
		Tabs:    []godeplugin.ViewTab{{ID: "tickets", Label: "工单"}, {ID: "docs", Label: "知识库"}},
		Filters: []godeplugin.ViewFilter{{ID: "mine", Label: "我的任务"}, {ID: "all", Label: "全部工单"}},
		Controls: &godeplugin.ViewControls{Menu: true, SaveAction: "save", DeleteAction: "delete",
			Sorts:  []godeplugin.ViewSort{{ID: "smart", Label: "智能排序"}, {ID: "end", Label: "截止日期", Direction: "asc"}},
			Fields: []godeplugin.ViewField{{ID: "status", Label: "状态", Options: []godeplugin.ViewFilter{{ID: "todo", Label: "待办"}, {ID: "qa", Label: "待测"}}}, {ID: "priority", Label: "优先级", Options: []godeplugin.ViewFilter{{ID: "P1", Label: "P1"}}}},
			Saved:  []godeplugin.ViewPreset{{Name: "紧急", Query: "退款", FilterID: "all", Options: godeplugin.ViewOptions{Sort: "end", Direction: "desc", Facets: map[string][]string{"priority": {"P1"}}}}},
		},
		Items:      []godeplugin.ViewItem{{ID: "jira:FOO-4", Title: "FOO-4 结算", Badge: "进行中", Card: &godeplugin.ViewCard{Key: "FOO-4", Priority: "P2", Deadline: "明天截止"}}},
		NextCursor: "2",
	}
	for _, width := range []float32{180, 264, 340} {
		a.sidebarWidth = width
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		for _, label := range []string{"切换视图", "筛选", "排序", "保存视图", "加载更多", "明天截止"} {
			box, ok := tt.Find(label)
			if !ok || box.X+box.W > width+60 || box.W < 7 {
				t.Errorf("%g: %s missing or clipped: %+v", width, label, box)
			}
		}
	}
	railClick(t, tt, "排序")
	if err := tt.ChooseMenuItem("截止日期"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.Options.Sort != "end" || st.Options.Direction != "asc" {
		t.Errorf("sort was not applied: %+v", st.Options)
	}
	railClick(t, tt, "筛选")
	railClick(t, tt, "待办")
	railClick(t, tt, "待测")
	railClick(t, tt, "P1")
	railClick(t, tt, "应用")
	if strings.Join(st.Options.Facets["status"], ",") != "todo,qa" || len(st.Options.Facets["priority"]) != 1 {
		t.Fatalf("missing filters: %+v", st.Options)
	}
	railClick(t, tt, "切换视图")
	if err := tt.ChooseMenuItem("紧急"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.Query != "退款" || st.Options.Direction != "desc" || st.FilterID != "all" || len(st.Options.Facets["status"]) != 0 {
		t.Fatal("saved view did not restore atomic search state")
	}
}

func TestSidebarSectionNavigationAndLocalActions(t *testing.T) {
	a, tt := newRailTestApp(t)
	dir := t.TempDir()
	railManifest(t, dir, 0)
	a.plugins.mgr.SetDevDirs([]string{dir})
	a.plugins.activeSidebarKey = "demo.plug000:main"
	st := a.ensurePluginSidebarState("demo.plug000", "main")
	st.LoadedOnce = true
	st.Tab = "docs"
	st.Result = &godeplugin.ViewQueryResult{Items: []godeplugin.ViewItem{{ID: "favorites", Title: "我的收藏", Section: &godeplugin.ViewSection{Preview: 1, Items: []godeplugin.ViewItem{
		{ID: "p1", Title: "文档一", QuickAction: &godeplugin.ActionButton{ID: "star", Icon: "star", Label: "取消收藏", Primary: true}},
		{ID: "p2", Title: "文档二"},
	}}}}}
	tt.Frame()
	if !tt.HasText("文档一") || tt.HasText("文档二") {
		t.Fatal("section did not respect preview")
	}
	if _, ok := tt.Find("取消收藏 · 文档一"); !ok {
		t.Error("favorite toggle missing")
	}
	railClick(t, tt, "全部")
	if !tt.HasText("文档二") {
		t.Fatal("section did not expand")
	}
	railClick(t, tt, "我的收藏")
	if tt.HasText("文档一") {
		t.Fatal("section did not collapse")
	}
}

func TestEnhancedPluginDocumentsHaveWorkingNavigationAndLocalControls(t *testing.T) {
	a, tt := newRailTestApp(t)
	a.showSidebar = false
	doc := &godeplugin.DocumentView{TabTitle: "DOC", KindBadge: "Confluence", Title: "排班同步技术方案", MarkdownBody: "# 方案概述\n\n只更新有差异的记录", Details: &godeplugin.DocumentDetails{
		QuickAction: &godeplugin.ActionButton{ID: "star", Label: "收藏", Icon: "star"},
		Related:     []godeplugin.LinkedItem{{ID: "DEMO-1", Title: "DEMO-1", Subtitle: "同步任务", DocumentURI: "gode-plugin://example/jira/DEMO-1"}},
	}}
	pt := &pluginDocTab{PluginID: "example", Key: "pdoc:gode-plugin://example/wiki/1", Title: "DOC", URI: "gode-plugin://example/wiki/1", View: doc, TOCOpen: true}
	a.plugins.tabs = []*pluginDocTab{pt}
	a.activatePluginTab(pt.Key)
	tt.Frame()
	for _, label := range []string{"关联工单", "DEMO-1", "收藏 · 排班同步技术方案"} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("missing %q in %v", label, tt.Texts())
		}
	}
	doc.Details = &godeplugin.DocumentDetails{Heading: "工单信息", Estimate: "8h", Spent: "3h", Remaining: "5h", Progress: .375}
	doc.Meta = []godeplugin.MetaItem{{Label: "经办人", Value: "Alice"}, {Label: "开始日期", Value: "2026-12-14"}}
	doc.Actions = []godeplugin.ActionButton{{ID: "time", Label: "查看排期"}}
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	for _, label := range []string{"工单信息", "Alice", "预估 8h", "已登记 3h", "剩余 5h", "查看排期"} {
		if !tt.HasText(label) {
			t.Errorf("missing %q in %v", label, tt.Texts())
		}
	}
}
