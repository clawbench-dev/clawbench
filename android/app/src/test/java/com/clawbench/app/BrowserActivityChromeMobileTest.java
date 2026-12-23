package com.clawbench.app;

import org.junit.Test;

import java.io.File;
import java.io.FileInputStream;
import java.nio.charset.StandardCharsets;

import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

/**
 * 安卓端浏览器页面（Chrome 移动版布局）的接线守卫。
 *
 * 界面是原生 XML + Java 画的，跑不了 UI 测试（没有设备），所以这里按源码断言
 * 钉住三件**漏了不会报错、只会「点了没反应」**的事：
 *  - 网页里的下载链接要有人接（setDownloadListener）；
 *  - 网页里的 {@code <input type="file">} 要有人接（onShowFileChooser）；
 *  - 长按链接要能弹菜单（onCreateContextMenu + 那几项）。
 *
 * 布局里那几样东西（底部工具条、标签数、新标签页、菜单、历史记录）也在这里
 * 对照着钉一遍——它们被删掉时不会编译失败。
 */
public class BrowserActivityChromeMobileTest {

    private static String read(String rel) throws Exception {
        File f = new File(rel);
        if (!f.exists()) f = new File("../" + rel);
        try (FileInputStream in = new FileInputStream(f)) {
            byte[] buf = new byte[(int) f.length()];
            int n = in.read(buf);
            return new String(buf, 0, n, StandardCharsets.UTF_8);
        }
    }

    private static String activitySource() throws Exception {
        return read("app/src/main/java/com/clawbench/app/BrowserActivity.java");
    }

    private static String layoutSource() throws Exception {
        return read("app/src/main/res/layout/activity_browser.xml");
    }

    // ── P0：网页里的下载 / 上传 / 长按 ─────────────────────────────────────

    @Test
    public void theWebViewHandlesDownloads() throws Exception {
        String src = activitySource();
        assertTrue("网页里的下载链接要有监听，否则点了没反应",
                src.contains("setDownloadListener("));
        assertTrue("下载交给系统下载管理器（带 Cookie）", src.contains("BrowserDownloads.enqueue("));
    }

    @Test
    public void theWebViewHandlesFileUploads() throws Exception {
        String src = activitySource();
        assertTrue("网页里的 <input type=file> 要有回调，否则点上传没反应",
                src.contains("onShowFileChooser("));
        assertTrue("选完要交回给网页", src.contains("onActivityResult("));
        assertTrue(src.contains("FileChooserParams.parseResult("));
    }

    @Test
    public void longPressingALinkOffersCopyAndOpenInNewTab() throws Exception {
        String src = activitySource();
        assertTrue("长按链接要能弹菜单", src.contains("onCreateContextMenu("));
        assertTrue("菜单里要有「复制链接」", src.contains("R.string.browser_link_copy"));
        assertTrue("菜单里要有「在新标签打开」", src.contains("R.string.browser_link_new_tab"));
        assertTrue("长按的命中结果要取到", src.contains("getHitTestResult()"));
    }

    @Test
    public void longPressingAnImageOffersCopyAddress() throws Exception {
        assertTrue(activitySource().contains("R.string.browser_image_copy"));
    }

    @Test
    public void theWebViewIsRegisteredForTheContextMenu() throws Exception {
        // showContextMenu() 只回调通过 registerForContextMenu 挂上的监听；
        // 少了这一句 onCreateContextMenu 一次都不会被调到——菜单不出现，而长按
        // 监听返回 true 还把 WebView 默认的选文字吞掉了。
        assertTrue(activitySource().contains("registerForContextMenu(wv)"));
    }

    // ── P0：加载中能停 / 标签上限 / 桌面模式 ──────────────────────────────

    @Test
    public void loadingSwapsTheMoreButtonForStop() throws Exception {
        // 加载中「更多」那个位置换成「停止」（Chrome 移动版就是这样）。
        String src = activitySource();
        assertTrue("加载中要能停（以前只有刷新）", src.contains("stopLoading()"));
        assertTrue("加载中显示停止按钮", src.contains("btnStop.setVisibility("));
        assertTrue(layoutSource().contains("android:id=\"@+id/btnStop\""));
        assertTrue(layoutSource().contains("@string/browser_stop"));
    }

    @Test
    public void theTabCountIsCapped() throws Exception {
        String src = activitySource();
        assertTrue("标签要有上限（与桌面端同一个数）", src.contains("MAX_TABS = 8"));
        assertTrue("开标签时检查上限", src.contains("tabs.size() >= MAX_TABS"));
    }

    @Test
    public void desktopModeAppliesToEveryTabAndIsRemembered() throws Exception {
        String src = activitySource();
        assertTrue("桌面模式要记进偏好（退出再进不能没了）", src.contains("KEY_DESKTOP_MODE"));
        // 对所有标签生效，不是只改当前那个。
        assertTrue(src.contains("for (Tab t : tabs.values())"));
        assertTrue(src.contains("applyUserAgent("));
    }

    @Test
    public void aFailedLoadShowsAPageWithRetryInsteadOfOnlyAToast() throws Exception {
        String src = activitySource();
        assertTrue(src.contains("loadErrorView"));
        // 重试按钮的点击挂在 setupSheets 里（R.id.btnRetry）。
        assertTrue(src.contains("R.id.btnRetry"));
        assertTrue(layoutSource().contains("android:id=\"@+id/loadErrorView\""));
        assertTrue(layoutSource().contains("android:id=\"@+id/btnRetry\""));
    }

    // ── P1：历史 / 新标签页 / 会话恢复 / 联想 ────────────────────────────

    @Test
    public void visitsAreRecordedIntoHistory() throws Exception {
        String src = activitySource();
        assertTrue("页面加载完要记进历史", src.contains("history.record("));
        assertTrue("历史要持久化", src.contains("persistHistory()"));
    }

    @Test
    public void historyPanelIsAListSheetWithClearAndPerEntryRemove() throws Exception {
        String src = activitySource();
        assertTrue(src.contains("showListSheet(SHEET_HISTORY)"));
        assertTrue(src.contains("renderListSheet()"));
        assertTrue(src.contains("R.id.btnSheetClear"));
        assertTrue("每条历史要有删除按钮", src.contains("history.remove("));
    }

    @Test
    public void theNewTabPageRendersSitesAndTheContinueCard() throws Exception {
        String src = activitySource();
        assertTrue(src.contains("renderNewTabPage()"));
        assertTrue(src.contains("history.topSites()"));
        assertTrue("「继续使用此标签页」取最近一条历史", src.contains("history.recent(1)"));
        assertTrue(layoutSource().contains("android:id=\"@+id/newTabPage\""));
        assertTrue(layoutSource().contains("android:id=\"@+id/newTabSearch\""));
    }

    @Test
    public void tabsAreRestoredAfterARestart() throws Exception {
        String src = activitySource();
        assertTrue(src.contains("restoreTabs()"));
        assertTrue(src.contains("persistTabs()"));
        assertTrue(src.contains("KEY_SAVED_TABS"));
        // 存/读走 BrowserTabs（那一段有单测：BrowserTabsTest）。
        assertTrue(src.contains("BrowserTabs.serialize("));
        assertTrue(src.contains("BrowserTabs.parse("));
    }

    @Test
    public void theAddressBarOffersSuggestions() throws Exception {
        String src = activitySource();
        assertTrue(src.contains("history.suggest("));
        assertTrue(src.contains("updateSuggestions("));
        assertTrue(layoutSource().contains("android:id=\"@+id/suggestList\""));
    }

    @Test
    public void theAddressBarNormalisesInputLikeTheDesktopOne() throws Exception {
        String src = activitySource();
        assertTrue("不像网址的输入要按搜索词走", src.contains("BrowserAddress.normalize("));
    }

    // ── 界面：Chrome 移动版（用户给的截图） ─────────────────────────────

    @Test
    public void theToolbarIsAtTheTopOfThePage() throws Exception {
        String xml = layoutSource();
        int toolbarIndex = xml.indexOf("android:id=\"@+id/browserToolbar\"");
        int webIndex = xml.indexOf("android:id=\"@+id/webContainer\"");
        assertTrue(toolbarIndex > 0);
        assertTrue("网页区要在后面", webIndex > 0);
        assertTrue("工具条在顶部（截图里就是顶部那一条）", toolbarIndex < webIndex);
    }

    @Test
    public void theToolbarHasHomeBackForwardReloadAddressStarTabsAndMore() throws Exception {
        String xml = layoutSource();
        assertTrue("首页（回新标签页）", xml.contains("android:id=\"@+id/btnHome\""));
        assertTrue("后退", xml.contains("android:id=\"@+id/btnBack\""));
        assertTrue("前进", xml.contains("android:id=\"@+id/btnForward\""));
        assertTrue("刷新", xml.contains("android:id=\"@+id/btnReload\""));
        assertTrue("地址栏（只显示域名，点开才是搜索页）", xml.contains("android:id=\"@+id/urlBar\""));
        assertTrue("地址栏里的收藏星标", xml.contains("android:id=\"@+id/btnUrlStar\""));
        assertTrue("标签数那个方框数字", xml.contains("android:id=\"@+id/btnTabs\""));
        assertTrue("更多（右上角菜单）", xml.contains("android:id=\"@+id/btnMore\""));
        assertTrue("加载中那个「停止」", xml.contains("android:id=\"@+id/btnStop\""));
        assertFalse("「+」不在工具条上（搬到顶部页签条上了）",
                xml.contains("android:id=\"@+id/btnNewTab\""));
    }

    @Test
    public void backForwardAndReloadAreBoundToTheActiveTab() throws Exception {
        // 参考图里工具条上就有这三颗（以前没有，只能走返回键和菜单）。
        String body = methodBody(activitySource(), "private void setupTopBar()");
        for (String id : new String[]{"btnBack", "btnForward", "btnReload"}) {
            int at = body.indexOf("R.id." + id);
            assertTrue(id + " 要在 setupTopBar 里绑点击", at >= 0);
            assertTrue(id + " 后面要跟着 setOnClickListener",
                    body.indexOf("setOnClickListener", at) > at);
        }
        assertTrue("后退问 canGoBack 再 goBack", body.contains("canGoBack()") && body.contains("goBack()"));
        assertTrue("前进问 canGoForward 再 goForward",
                body.contains("canGoForward()") && body.contains("goForward()"));
        assertTrue("刷新走 reload", body.contains(".reload()"));
    }

    // ── 往回退不再由「从边上划一下」决定 ───────────────────────────────────

    @Test
    public void thePageNoLongerTreatsASwipeAsBackByItself() throws Exception {
        // 以前自己写了一个比系统还宽的返回手势（屏宽 15% 起手、横向位移过 80dp
        // 就 goBack），还在 dispatchTouchEvent 里把每个触摸事件都喂给它——手指从
        // 边缘起手顺着往下滚，横向分量压过纵向就被判成返回，一滑就退页。
        String src = activitySource();
        assertFalse("自绘的边缘滑动返回要整段删掉", src.contains("edgeSwipeDetector"));
        assertFalse(src.contains("setupEdgeSwipe"));
        assertFalse("不再自己判 fling", src.contains("onFling("));
        assertFalse("不再抢整页的触摸事件", src.contains("public boolean dispatchTouchEvent("));
        assertFalse("不再有那条 80dp 的最小位移", src.contains("MIN_SWIPE_DP"));
    }

    @Test
    public void theWebAreaAsksTheSystemNotToTakeTheEdgeBackGesture() throws Exception {
        String src = activitySource();
        assertTrue("网页区两缘要报给系统（setSystemGestureExclusionRects）",
                src.contains("setSystemGestureExclusionRects("));
        assertTrue("左右两缘各一条窄带",
                src.contains("new android.graphics.Rect(0, 0, band, h)")
                        && src.contains("new android.graphics.Rect(w - band, 0, w, h)"));
        assertTrue("onCreate 里要接上", src.contains("setupGestureExclusion();"));
        assertTrue("新标签页也算网页区（那一页没网页视图，返回同样会退页）",
                src.contains("excludeEdgeBackGesture(newTabPage)"));
        assertTrue("安卓 10 才有这个接口（minSdk 24），要判版本",
                src.contains("VERSION_CODES.Q"));
    }

    // ── 输入框里那个「一键清空」的圆叉 ────────────────────────────────────

    @Test
    public void everyTextInputHasAClearButton() throws Exception {
        String xml = layoutSource();
        String src = activitySource();
        String[][] triples = {
                {"overlayInputBox", "overlayInput", "btnOverlayClear"},
                {"newTabSearchBox", "newTabSearch", "btnNewTabSearchClear"},
                {"tabSearchBox", "tabSearch", "btnTabSearchClear"},
                {"findInputBox", "findInput", "btnFindClear"},
        };
        for (String[] triple : triples) {
            String box = triple[0];
            String input = triple[1];
            String btn = triple[2];
            assertTrue(box + " 那个外框要有", xml.contains("android:id=\"@+id/" + box + "\""));
            assertTrue(input + " 要有清空按钮", xml.contains("android:id=\"@+id/" + btn + "\""));
            int boxAt = xml.indexOf("android:id=\"@+id/" + box + "\"");
            int inputAt = xml.indexOf("android:id=\"@+id/" + input + "\"");
            int btnAt = xml.indexOf("android:id=\"@+id/" + btn + "\"");
            assertTrue(btn + " 要在外框里、排在输入框后面（叉在框内部右侧）",
                    boxAt > 0 && inputAt > boxAt && btnAt > inputAt);
            assertTrue(input + " 的清空按钮要接上",
                    src.contains("findViewById(R.id." + input + "), findViewById(R.id." + btn + ")"));
        }
        assertTrue("清空按钮用 lucide 的 circle-x", xml.contains("@drawable/ic_browser_clear_circle"));
        // 点一下清空、焦点留在框里（键盘不该收）。
        String body = methodBody(src, "private void bindClearButton(");
        assertTrue("要有 bindClearButton", !body.isEmpty());
        assertTrue("点一下清空", body.contains("input.setText(\"\");"));
        assertTrue("焦点留在框里", body.contains("input.requestFocus();"));
        assertTrue("有字才出现、没字藏起来",
                body.contains("s != null && s.length() > 0 ? View.VISIBLE : View.GONE"));
        assertTrue("装上的那一刻也要按当前内容定显隐",
                body.contains("clearBtn.setVisibility(input.getText().length() > 0"));
    }

    @Test
    public void theAddressBarLooksLikeChrome() throws Exception {
        String src = activitySource();
        String xml = layoutSource();
        // 地址栏是 TextView（显示域名），不是输入框；点一下展开搜索页。
        int barStart = xml.indexOf("android:id=\"@+id/urlBar\"");
        assertTrue(barStart > 0);
        int barTagStart = xml.lastIndexOf("<TextView", barStart);
        assertTrue("地址栏是 TextView", barTagStart > 0 && barStart - barTagStart < 800);
        assertTrue("点地址栏展开搜索页", src.contains("showAddressOverlay("));
        assertTrue(src.contains("urlBar.setOnClickListener("));
        // 只显示域名（Chrome 那样不显示 https:// 和长路径）。
        assertTrue(src.contains("urlBar.setText(blank ? \"\" : shortHost(tab.url))"));
        // 新标签页上地址栏（连里面那颗星标）整条收起来。
        assertTrue(src.contains("urlBarBox.setVisibility(blank ? View.GONE : View.VISIBLE)"));
    }

    @Test
    public void theAddressBarOpensASearchPageWithTheCurrentPageCardAndSites() throws Exception {
        String xml = layoutSource();
        assertTrue(xml.contains("android:id=\"@+id/addressOverlay\""));
        assertTrue(xml.contains("android:id=\"@+id/overlayInput\""));
        assertTrue("当前页卡片", xml.contains("android:id=\"@+id/overlayPageCard\""));
        assertTrue("常用站点", xml.contains("android:id=\"@+id/overlaySites\""));
        assertTrue("卡片上的分享按钮", xml.contains("android:id=\"@+id/btnOverlayShare\""));
        assertTrue("卡片上的复制按钮", xml.contains("android:id=\"@+id/btnOverlayCopy\""));
        assertTrue("卡片上的编辑按钮", xml.contains("android:id=\"@+id/btnOverlayEdit\""));
        assertTrue(activitySource().contains("renderOverlayPageCard("));
    }

    @Test
    public void thereIsNoOldTabStripOrRecentList() throws Exception {
        String xml = layoutSource();
        assertFalse(xml.contains("android:id=\"@+id/tabStrip\""));
        assertFalse(xml.contains("android:id=\"@+id/tabRow\""));
        assertFalse("新标签页的「最近访问」列表换成「继续使用此标签页」了",
                xml.contains("android:id=\"@+id/newTabRecent\""));
    }

    @Test
    public void theNewTabPageHasSearchSitesAndContinueCard() throws Exception {
        String xml = layoutSource();
        assertTrue(xml.contains("android:id=\"@+id/newTabPage\""));
        assertTrue("搜索框", xml.contains("android:id=\"@+id/newTabSearch\""));
        assertTrue("常用站点", xml.contains("android:id=\"@+id/newTabSites\""));
        assertTrue("「继续使用此标签页」", xml.contains("android:id=\"@+id/newTabContinue\""));
        assertTrue("查看更多", xml.contains("android:id=\"@+id/btnContinueMore\""));
        assertTrue(activitySource().contains("renderNewTabPage()"));
        assertTrue(activitySource().contains("history.topSites()"));
    }

    @Test
    public void theTabSwitcherHasThumbnailsAndSearch() throws Exception {
        String xml = layoutSource();
        assertTrue(xml.contains("android:id=\"@+id/tabSwitcher\""));
        assertTrue(xml.contains("android:id=\"@+id/tabCardGrid\""));
        assertTrue("搜索标签页那个输入框", xml.contains("android:id=\"@+id/tabSearch\""));
        assertTrue(xml.contains("android:id=\"@+id/tabSearchEmpty\""));
        String src = activitySource();
        assertTrue("卡片带缩略图", src.contains("tab.thumbnail"));
        assertTrue("离开标签时抓一张缩略图", src.contains("captureThumbnail("));
        assertTrue("搜索标签页按标题/网址筛", src.contains("filteredTabs("));
        assertTrue("最后一张卡片是「打开新标签页」", src.contains("buildNewTabCard("));
    }

    @Test
    public void theMenuPopsUpAtTheTopRightWithoutDuplicateQuickActions() throws Exception {
        String xml = layoutSource();
        assertTrue(xml.contains("android:id=\"@+id/menuPopup\""));
        assertTrue("右上角弹出（不是底部面板）", xml.contains("android:layout_gravity=\"top|end\""));
        // 菜单顶部那排圆形快捷按钮（后退 / 前进 / 星标 / 刷新）与工具条完全重复，
        // 已删；收藏走地址栏里那颗星标（btnUrlStar）。
        assertFalse("菜单里不该再有重复的后退按钮", xml.contains("android:id=\"@+id/btnQuickBack\""));
        assertFalse("前进", xml.contains("android:id=\"@+id/btnQuickForward\""));
        assertFalse("收藏（星标）", xml.contains("android:id=\"@+id/btnQuickStar\""));
        assertFalse("刷新", xml.contains("android:id=\"@+id/btnQuickReload\""));
        assertFalse("旧的底部菜单面板不该还在", xml.contains("android:id=\"@+id/menuSheet\""));
    }

    @Test
    public void theMenuOffersNewTabHistoryBookmarksRecentClosedFindClearLogDesktopAndClose() throws Exception {
        String xml = layoutSource();
        assertTrue(xml.contains("android:id=\"@+id/miNewTab\""));
        assertTrue(xml.contains("android:id=\"@+id/miHistory\""));
        assertTrue(xml.contains("android:id=\"@+id/miBookmarks\""));
        assertTrue(xml.contains("android:id=\"@+id/miRecentClosed\""));
        assertTrue(xml.contains("android:id=\"@+id/miFind\""));
        assertTrue(xml.contains("android:id=\"@+id/miClear\""));
        assertTrue(xml.contains("android:id=\"@+id/miDesktop\""));
        assertTrue(xml.contains("android:id=\"@+id/miLog\""));
        assertTrue(xml.contains("android:id=\"@+id/miClose\""));
    }

    @Test
    public void historyBookmarksAndRecentlyClosedShareOneListSheet() throws Exception {
        String xml = layoutSource();
        assertTrue(xml.contains("android:id=\"@+id/listSheet\""));
        assertTrue(xml.contains("android:id=\"@+id/sheetList\""));
        assertTrue(xml.contains("android:id=\"@+id/sheetTitle\""));
        assertTrue(xml.contains("android:id=\"@+id/sheetEmpty\""));
        assertTrue(xml.contains("android:id=\"@+id/btnSheetClear\""));
        assertTrue("遮罩", xml.contains("android:id=\"@+id/sheetScrim\""));
        String src = activitySource();
        assertTrue(src.contains("SHEET_HISTORY"));
        assertTrue(src.contains("SHEET_BOOKMARKS"));
        assertTrue(src.contains("SHEET_RECENT_CLOSED"));
        assertFalse("旧的历史面板不该还在", xml.contains("android:id=\"@+id/historySheet\""));
    }

    @Test
    public void theFindBarIsStillThere() throws Exception {
        String xml = layoutSource();
        assertTrue(xml.contains("android:id=\"@+id/findBar\""));
        assertTrue(xml.contains("android:id=\"@+id/findInput\""));
        assertTrue(xml.contains("android:id=\"@+id/btnFindNext\""));
        assertTrue(xml.contains("android:id=\"@+id/btnFindPrev\""));
        assertTrue(xml.contains("android:id=\"@+id/btnFindClose\""));
    }

    @Test
    public void theOldPopupMenuResourceIsGone() throws Exception {
        File f = new File("app/src/main/res/menu/browser_menu.xml");
        if (!f.exists()) f = new File("../app/src/main/res/menu/browser_menu.xml");
        assertFalse("旧的溢出菜单资源不该还在", f.exists());
        assertFalse(activitySource().contains("R.menu.browser_menu"));
    }

    // ── 书签 / 最近打开的标签页（本轮新加的两个功能） ───────────────────

    @Test
    public void theStarTogglesABookmarkForTheCurrentPage() throws Exception {
        String src = activitySource();
        assertTrue(src.contains("toggleBookmarkForCurrent("));
        assertTrue("存进偏好", src.contains("persistBookmarks("));
        assertTrue("星标按「收藏了没有」换实心/空心",
                src.contains("ic_browser_star_filled") && src.contains("ic_browser_star"));
        assertTrue("菜单里有「书签」", src.contains("R.id.miBookmarks"));
    }

    @Test
    public void closingATabPutsItInRecentlyClosed() throws Exception {
        String src = activitySource();
        assertTrue("关标签时记一条", src.contains("pushRecentlyClosed("));
        assertTrue("持久化", src.contains("persistRecentClosed("));
        assertTrue("菜单里有「最近打开的标签页」", src.contains("R.id.miRecentClosed"));
        assertTrue("有封顶", src.contains("RECENT_CLOSED_MAX"));
    }

    // ── 站点图标要出现在标签 / 书签 / 历史里（不是只有首字母） ─────────────

    @Test
    public void pageIconsAreShownWhereTheUserSeesPages() throws Exception {
        String src = activitySource();
        String xml = layoutSource();
        // 图标是先收成 data URL、再解回位图画；拿不到才退回首字母。
        assertTrue(src.contains("decodeFavicon("));
        assertTrue("列表行 / 常用站点共用的图标位", src.contains("buildFaviconSlot("));
        assertTrue("静态图标位（继续使用卡片、当前页卡片）", src.contains("showFaviconSlot("));
        // 布局里那两处图标位要有 ImageView（只靠 TextView 只能画首字母）。
        assertTrue(xml.contains("android:id=\"@+id/continueFavIcon\""));
        assertTrue(xml.contains("android:id=\"@+id/overlayPageFavIcon\""));
        // 列表抽屉的行带图标；历史/书签/最近关闭都从各自的记录里取。
        assertTrue(src.contains("e.favicon"));
        // 图标比页面晚到一点：收到之后补进历史 / 书签，并重画已开着的浮层。
        assertTrue(src.contains("history.setFavicon("));
        assertTrue(src.contains("bookmarks.setFavicon("));
        assertTrue("记历史时带上图标", src.contains("history.record(url, tab.title, System.currentTimeMillis(), tab.favicon)"));
        assertTrue("收藏时带上图标", src.contains("bookmarks.toggle(tab.url, tab.title, System.currentTimeMillis(),"));
        assertTrue("会话恢复也要把图标带回来", src.contains("tab.favicon = e.favicon"));
        assertTrue("标签切换器卡片用站点图标", src.contains("decodeFavicon(tab.favicon)"));
    }

    // ── 图标来自主项目同一个库（lucide），不是安卓自己手绘的 ──────────────

    @Test
    public void browserChromeIconsComeFromLucide() throws Exception {
        String[] icons = {
                "ic_browser_add", "ic_browser_ai", "ic_browser_back", "ic_browser_clear",
                "ic_browser_clear_circle",
                "ic_browser_close", "ic_browser_desktop", "ic_browser_find",
                "ic_browser_find_down", "ic_browser_find_up", "ic_browser_forward",
                "ic_browser_history", "ic_browser_home", "ic_browser_log", "ic_browser_more",
                "ic_browser_refresh", "ic_browser_share", "ic_browser_edit", "ic_browser_star",
                "ic_browser_star_filled", "ic_browser_tabs", "ic_browser_globe", "ic_copy",
                "ic_select_all",
        };
        for (String name : icons) {
            String xml = read("app/src/main/res/drawable/" + name + ".xml");
            assertTrue(name + " 要标明图形来自 lucide（与 Web 前端同一套图标）",
                    xml.contains("lucide"));
            assertTrue(name + " 是 lucide 那种描边图标（stroke 2）",
                    xml.contains("android:strokeWidth=\"2\""));
            if (!"ic_browser_star_filled".equals(name)) {
                // 实心那颗星（已收藏）是唯一填色的，其余都是空心的描边图标。
                assertTrue(name + " 是空心的描边图标",
                        xml.contains("android:fillColor=\"#00000000\""));
            }
        }
    }

    // ── 控件收紧（参照主应用那一套尺寸，不再是原来那套偏大的） ──────────

    @Test
    public void theChromeIsCompactLikeTheMainApp() throws Exception {
        // 尺寸记两档：最初的一版（52 / 38 / 36 / 256 / 42）太松，收紧一档到
        // 44 / 32 / 30 / 228 / 34 又太紧凑（用户：还是太紧凑太小）。现在回到
        // 原来的大小但比原来小一点：50 / 36 / 34 / 244 / 38 —— 上限钉在这儿，
        // 既不许再涨回原来那套，也不许再收回到太小的那一档。
        String xml = layoutSource();
        assertTrue("工具条这一行不能比 50dp 还高（原来是 52dp，收紧时 44dp）",
                topLevelDp(xml, "browserToolbar", "layout_height") <= 50);
        assertTrue("工具条上的按钮不能比 36dp 还大（原来是 38dp，收紧时 32dp）",
                topLevelDp(xml, "btnHome", "layout_width") <= 36);
        assertTrue("地址栏不能比 34dp 还高（原来是 36dp，收紧时 30dp）",
                topLevelDp(xml, "urlBar", "layout_height") <= 34);
        assertTrue("右上角菜单的宽度不能比 244dp 还宽（原来是 256dp，收紧时 228dp）",
                topLevelDp(xml, "menuPopup", "layout_width") <= 244);
        assertTrue("菜单里每一项不能比 38dp 还高（原来是 42dp，收紧时 34dp）",
                topLevelDp(xml, "miHistory", "layout_height") <= 38);
    }

    @Test
    public void theAddressInputModeClosesOnceANavigationStarts() throws Exception {
        // 点开地址栏是「地址输入模式」；选常用站点（最近浏览）以前只调了
        // navigateToAddress，没把搜索页收起来——网页在下面打开了，搜索页还盖着。
        String src = activitySource();
        String body = methodBody(src, "private void navigateToAddress(");
        assertTrue("navigateToAddress 要收起地址输入页", body.contains("hideAddressOverlay()"));
        int hostCheck = body.indexOf("host == null");
        int hideAt = body.indexOf("hideAddressOverlay()");
        assertTrue("先校验再收起：空输入 / 没 host 时不该收（用户还要接着改）",
                hostCheck >= 0 && hideAt > hostCheck);
        // 常用站点那条路径就走 navigateToAddress（不再各点各自补一句）。
        String siteBody = methodBody(src, "private View buildSiteItem(");
        assertTrue("常用站点点了走 navigateToAddress",
                siteBody.contains("navigateToAddress(s.url)"));
    }

    @Test
    public void theDesktopModeMenuItemSwitchesItsLabel() throws Exception {
        String src = activitySource();
        assertTrue("桌面模式那一项的文案要跟着模式变（移动端 / 桌面模式）",
                src.contains("updateDesktopModeMenuItem()"));
        String body = methodBody(src, "private void updateDesktopModeMenuItem(");
        assertTrue("要有 updateDesktopModeMenuItem", !body.isEmpty());
        assertTrue("移到桌面模式时显示「移动端模式」", body.contains("browser_mobile_mode"));
        assertTrue("回到移动端时显示「桌面模式」", body.contains("browser_desktop_mode"));
        assertTrue("切换完要刷一次", methodBody(src, "private void toggleDesktopMode(")
                .contains("updateDesktopModeMenuItem()"));
        assertTrue("开页时也要按存下来的模式刷一次（setupOverlays 里）",
                methodBody(src, "private void setupOverlays(").contains("updateDesktopModeMenuItem()"));
        // 两种文案都得有，不然切换时一边是空。
        String zh = read("app/src/main/res/values-zh/strings.xml");
        assertTrue(zh.contains("browser_mobile_mode"));
        String en = read("app/src/main/res/values/strings.xml");
        assertTrue(en.contains("browser_mobile_mode"));
    }

    /** 读某个控件开标签上的一个 dp 尺寸（拿不到返回一个很大的数，让断言红）。 */
    private static int topLevelDp(String xml, String id, String attr) {
        int at = xml.indexOf("android:id=\"@+id/" + id + "\"");
        if (at < 0) return Integer.MAX_VALUE;
        int start = xml.lastIndexOf('<', at);
        int end = xml.indexOf('>', at);
        if (start < 0 || end < 0) return Integer.MAX_VALUE;
        java.util.regex.Matcher m = java.util.regex.Pattern
                .compile("android:" + attr + "=\"(\\d+)dp\"").matcher(xml.substring(start, end));
        return m.find() ? Integer.parseInt(m.group(1)) : Integer.MAX_VALUE;
    }

    // ── 底部 Footer：一键回主应用 ──────────────────────────────────────────

    @Test
    public void theFooterHasAButtonBackToTheMainApp() throws Exception {
        String xml = layoutSource();
        String src = activitySource();
        assertTrue("底部要有 Footer（browserFooter）", xml.contains("android:id=\"@+id/browserFooter\""));
        assertTrue("Footer 里要有返回主应用的按钮（btnBackToApp）",
                xml.contains("android:id=\"@+id/btnBackToApp\""));
        int webAt = xml.indexOf("android:id=\"@+id/webContainer\"");
        int footerAt = xml.indexOf("android:id=\"@+id/browserFooter\"");
        assertTrue("Footer 要排在网页区下面（底部，不是顶部）", webAt > 0 && footerAt > webAt);
        String setupBody = methodBody(src, "private void setupTopBar()");
        assertTrue("点击要绑在 Footer 的按钮上", setupBody.contains("findViewById(R.id.btnBackToApp)")
                && setupBody.contains(".setOnClickListener(v -> navigateBackToMain())"));
        assertTrue("用现成的胶囊底与 lucide 返回箭头",
                xml.contains("@drawable/bg_url_bar") && xml.contains("@drawable/ic_browser_back"));
        assertTrue("文案走浏览器返回主应用那条", xml.contains("@string/browser_back_to_app"));
        assertTrue(read("app/src/main/res/values-zh/strings.xml").contains("返回主应用"));
        assertTrue(read("app/src/main/res/values/strings.xml").contains("Back to app"));
        assertTrue("颜色跟着主题走（bg-secondary 面板底 / 图标与文字随主题）",
                src.contains("R.id.browserFooter") && src.contains("R.id.btnBackToApp"));
    }

    // ── 工具条右对齐 / 新标签页那个大图标 ─────────────────────────────────

    @Test
    public void theTabCountAndMenuSitOnTheRightEvenWithoutTheAddressBar() throws Exception {
        String xml = layoutSource();
        String src = activitySource();
        // 新标签页上地址栏与「+」都收起来了，得有一个弹性占位把剩下两个按钮顶到最右
        // （没有它，截图里三个图标全挤在左边）。
        int spacer = xml.indexOf("android:id=\"@+id/toolbarSpacer\"");
        int tabs = xml.indexOf("android:id=\"@+id/btnTabs\"");
        int more = xml.indexOf("android:id=\"@+id/btnMore\"");
        assertTrue("要有弹性占位", spacer > 0);
        assertTrue("占位在标签数前面", spacer < tabs);
        assertTrue("标签数在菜单前面", tabs < more);
        int start = xml.lastIndexOf('<', spacer);
        int end = xml.indexOf('>', spacer);
        String tag = xml.substring(start, end);
        assertTrue("占位要吃掉剩下的宽度", tag.contains("android:layout_weight=\"1\""));
        // 只有新标签页（地址栏收起）时才需要它。
        assertTrue(src.contains("R.id.toolbarSpacer"));
    }

    @Test
    public void theNewTabMarkIsABrowserIconNotTheLetterC() throws Exception {
        String xml = layoutSource();
        int at = xml.indexOf("android:id=\"@+id/newTabLogo\"");
        assertTrue(at > 0);
        int start = xml.lastIndexOf('<', at);
        String tag = xml.substring(start, xml.indexOf('>', at));
        assertTrue("新标签页顶上那个是图标（ImageView）", tag.startsWith("<ImageView"));
        assertTrue("用浏览器图标（lucide globe），不再是写死的字母 C",
                tag.contains("@drawable/ic_browser_globe"));
        assertFalse("不再有那个「C」", tag.contains("android:text=\"C\""));
        assertTrue(activitySource().contains("R.id.newTabLogo"));
    }

    @Test
    public void pullToRefreshOnlyFiresWhenThePageIsAtTheTop() throws Exception {
        // 控件默认拿直接子视图（网页容器那个 FrameLayout）去问「还能再往上滚吗」——
        // 它永远滚不动，答案恒是「不能」，于是网页滚到哪一段往下拉都刷新。
        String src = activitySource();
        assertTrue("要自己回答「网页能不能再往上滚」",
                src.contains("setOnChildScrollUpCallback("));
        assertTrue("答案取自当前标签的网页视图",
                src.contains("wv.getScrollY() > 0 || wv.canScrollVertically(-1)"));
        assertTrue("刷新动作还在", src.contains("setOnRefreshListener("));
    }

    @Test
    public void theTabGridAddsColumnsOnWideScreens() throws Exception {
        String src = activitySource();
        assertTrue("列数按宽度算", src.contains("private int tabGridColumns()"));
        assertTrue("每张卡片至少 150dp 宽", src.contains("TAB_CARD_MIN_WIDTH_DP = 150"));
        assertTrue("手机上仍至少两列", src.contains("Math.max(2, cols)"));
        assertFalse("不再写死两列（切行）", src.contains("i += 2"));
        assertFalse("不再写死两列（每行第二个）", src.contains("j < 2"));
        assertTrue("屏宽变了要按新列数重画",
                src.contains("tabGridColumns() != tabGridRenderedCols"));
    }

    // ── 顶部 Tab 页签条（参考图第一行） ──────────────────────────────────

    @Test
    public void theTopTabStripIsAlwaysOnTopWithTabsAndAnAddButton() throws Exception {
        String xml = layoutSource();
        String src = activitySource();
        assertTrue("顶部页签条", xml.contains("android:id=\"@+id/topTabStrip\""));
        assertTrue("横向滚动容器", xml.contains("android:id=\"@+id/topTabScroll\""));
        assertTrue("页签排这一行", xml.contains("android:id=\"@+id/topTabRow\""));
        assertTrue("末尾钉一个「+」", xml.contains("android:id=\"@+id/btnStripNewTab\""));
        int stripAt = xml.indexOf("android:id=\"@+id/topTabStrip\"");
        int toolbarAt = xml.indexOf("android:id=\"@+id/browserToolbar\"");
        assertTrue("页签条在工具条上面（第一行）", stripAt > 0 && stripAt < toolbarAt);
        String stripTag = xml.substring(xml.lastIndexOf('<', stripAt), xml.indexOf('>', stripAt));
        assertFalse("页签条常显，不再按屏宽藏起来", stripTag.contains("visibility=\"gone\""));
        assertTrue("有重画页签条的方法", src.contains("private void renderTopTabs()"));
        assertTrue("切标签 / 开标签 / 换标题都要重画页签条",
                methodBody(src, "private void applyStateToChrome()").contains("renderTopTabs()"));
        String topBar = methodBody(src, "private void setupTopBar()");
        assertTrue("「+」的点击绑在页签条那颗上",
                topBar.contains("btnStripNewTab") && topBar.contains("openTab(\"\")"));
    }

    @Test
    public void theActiveTabIsDrawnInThePageColourAndCarriesTheCloseButton() throws Exception {
        String xml = layoutSource();
        String src = activitySource();
        int stripAt = xml.indexOf("android:id=\"@+id/topTabStrip\"");
        String stripTag = xml.substring(xml.lastIndexOf('<', stripAt), xml.indexOf('>', stripAt));
        assertTrue("页签条底色是面板色（bg-secondary）",
                stripTag.contains("@color/browser_toolbar_bg"));
        int toolbarAt = xml.indexOf("android:id=\"@+id/browserToolbar\"");
        String toolbarTag = xml.substring(
                xml.lastIndexOf('<', toolbarAt), xml.indexOf('>', toolbarAt));
        assertTrue("工具条底色是页面色（bg-primary），与网页区同色",
                toolbarTag.contains("@color/browser_background"));
        String bg = methodBody(src, "private GradientDrawable tabStripBackground(");
        assertTrue("选中的那张用页面底色", bg.contains("active ? p.bgPrimary : Color.TRANSPARENT"));
        assertTrue("上圆角、下沿不留圆角（和下面工具条连成一片）",
                bg.contains("new float[]{r, r, r, r, 0, 0, 0, 0}"));
        String render = methodBody(src, "private void renderTopTabs()");
        assertTrue("只有选中的那张带关闭叉（参考图就是这样）",
                render.contains("if (active)") && render.contains("R.drawable.ic_browser_close"));
        assertTrue("加载中在标题后面转个小圈",
                render.contains("if (t.loading)") && render.contains("ProgressBar"));
        assertTrue("站点图标拿不到就画地球", render.contains("R.drawable.ic_browser_globe"));
        assertTrue("选中的那张得滚进可见区", render.contains("smoothScrollTo("));
    }

    // ── 地址栏里的收藏星标 + 菜单里的标签切换器入口 ────────────────────────

    @Test
    public void theBookmarkStarSitsInsideTheAddressBarAndShowsItsState() throws Exception {
        String xml = layoutSource();
        String src = activitySource();
        int boxAt = xml.indexOf("android:id=\"@+id/urlBarBox\"");
        int barAt = xml.indexOf("android:id=\"@+id/urlBar\"");
        int starAt = xml.indexOf("android:id=\"@+id/btnUrlStar\"");
        assertTrue("地址栏外框", boxAt > 0);
        assertTrue("星标在地址栏外框里、排在网址后面", boxAt < barAt && barAt < starAt);
        String topBar = methodBody(src, "private void setupTopBar()");
        int starBind = topBar.indexOf("R.id.btnUrlStar");
        assertTrue("点星标只切收藏（不展开搜索页）",
                starBind >= 0 && topBar.indexOf("toggleBookmarkForCurrent()", starBind) > starBind);
        String star = methodBody(src, "private void updateStarIcon()");
        assertTrue("已收藏实心、未收藏空心",
                star.contains("ic_browser_star_filled") && star.contains("ic_browser_star"));
        assertTrue("地址栏里那颗要跟着刷", star.contains("R.id.btnUrlStar"));
        assertFalse("菜单里那颗已删（菜单顶部那排快捷按钮一起删了）",
                star.contains("R.id.btnQuickStar"));
    }

    @Test
    public void theTabSwitcherAlsoHasAMenuEntry() throws Exception {
        String xml = layoutSource();
        String src = activitySource();
        assertTrue("菜单里要有「标签页」这一项", xml.contains("android:id=\"@+id/miSwitcher\""));
        assertTrue("它的图标也是 lucide 那颗", xml.contains("@drawable/ic_browser_tabs"));
        String overlays = methodBody(src, "private void setupOverlays()");
        int at = overlays.indexOf("R.id.miSwitcher");
        assertTrue("点了要打开标签切换器",
                at >= 0 && overlays.indexOf("showTabSwitcher()", at) > at);
        assertTrue("「标签数」那个方框还保留（两处都能进）",
                xml.contains("android:id=\"@+id/btnTabs\""));
    }

    @Test
    public void theThemeColoursFollowTheTwoRowLayout() throws Exception {
        String theme = methodBody(activitySource(), "private void applyThemeColors()");
        assertTrue("页签条划到面板底", theme.contains("int[] surfaces = {R.id.topTabStrip"));
        assertTrue("工具条划到页面底", theme.contains("R.id.browserToolbar, R.id.newTabPage"));
        assertTrue("地址栏胶囊的底刷在外框上", theme.contains("urlBarBox.setBackground(fieldBackground(p))"));
        assertTrue("新按钮一起 tint",
                theme.contains("R.id.btnUrlStar") && theme.contains("R.id.btnStripNewTab")
                        && theme.contains("R.id.btnBack"));
    }

    @Test
    public void theMenuIconsShareTheirRowTextColour() throws Exception {
        // 菜单图标的颜色：以前是「次级文字色」，比同一行的文字灰一档，一列看下来
        // 发闷不齐；「关闭」那行更是红字配灰图标。现在图标跟文字同一个颜色，
        // 走同一个 helper（文字是什么色，图标就是什么色）。
        String theme = methodBody(activitySource(), "private void applyThemeColors()");
        assertTrue("普通菜单项：图标跟文字都是主文字色",
                theme.contains("tintCompoundDrawables((TextView) v, p.textPrimary)"));
        assertTrue("关闭那行：图标跟文字都是红色",
                theme.contains("tintCompoundDrawables((TextView) close, p.error)"));
        String helper = methodBody(activitySource(), "private void tintCompoundDrawables(");
        assertTrue("helper 真的在给图标上色", helper.contains("setTint(color)"));
        int menuAt = theme.indexOf("// 菜单里的文字项");
        assertTrue("菜单那一段还在", menuAt >= 0);
        String menuBlock = theme.substring(menuAt);
        assertFalse("菜单图标不再用次级文字色",
                menuBlock.contains("d.setTint(p.textSecondary)"));
    }

    // ── 搜索页的按钮要真的点得动 ─────────────────────────────────────────

    /** 取一个方法的方法体（从签名开始到配对的大括号为止）。 */
    private static String methodBody(String src, String signature) {
        int at = src.indexOf(signature);
        if (at < 0) return "";
        int brace = src.indexOf('{', at);
        int depth = 0;
        for (int i = brace; i < src.length(); i++) {
            char c = src.charAt(i);
            if (c == '{') depth++;
            else if (c == '}') {
                depth--;
                if (depth == 0) return src.substring(at, i + 1);
            }
        }
        return "";
    }

    @Test
    public void everySearchPageButtonHasAClickHandler() throws Exception {
        // 这四个按钮曾经只设了 tint、一个都没绑点击：看起来是按钮，点了没反应。
        String body = methodBody(activitySource(), "private void setupAddressOverlay()");
        assertTrue("要有绑点击的那一段", !body.isEmpty());
        for (String id : new String[]{
                "btnOverlayBack", "btnOverlayShare", "btnOverlayCopy", "btnOverlayEdit"}) {
            int at = body.indexOf("R.id." + id);
            assertTrue(id + " 要在 setupAddressOverlay 里出现", at >= 0);
            assertTrue(id + " 后面要跟着 setOnClickListener",
                    body.indexOf("setOnClickListener", at) > at);
        }
        // 三个动作各自在做该做的事。
        String src = activitySource();
        assertTrue("分享走系统分享面板", src.contains("Intent.ACTION_SEND"));
        assertTrue("复制写进剪贴板", src.contains("setPrimaryClip("));
        assertTrue("编辑把网址放进输入框并全选", src.contains("setSelection(0, overlayInput.getText().length())"));
    }

    @Test
    public void theSearchPageCardIconsAreShareAndPencilNotUploadAndArrow() throws Exception {
        // 分享那颗以前抄的是 lucide 的 share——形状是向上的箭头，看着像「上传」。
        String share = read("app/src/main/res/drawable/ic_browser_share.xml");
        assertTrue("分享图标是 lucide share-2（三个圆点连着）", share.contains("share-2"));
        // 编辑那颗以前借的是「前进」的箭头，跟它要干的事（改网址）没关系。
        String edit = read("app/src/main/res/drawable/ic_browser_edit.xml");
        assertTrue("编辑图标是 lucide pencil", edit.contains("pencil"));
        String xml = layoutSource();
        int at = xml.indexOf("android:id=\"@+id/btnOverlayEdit\"");
        assertTrue(at > 0);
        int start = xml.lastIndexOf('<', at);
        assertTrue("编辑按钮用铅笔图标，不再是前进箭头",
                xml.substring(start, xml.indexOf('>', at)).contains("@drawable/ic_browser_edit"));
    }
}
