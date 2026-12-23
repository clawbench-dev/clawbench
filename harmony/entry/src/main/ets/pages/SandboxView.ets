import { webview } from '@kit.ArkWeb';
import { browserUrl, loopbackUrl } from '../models/BrowserPolicy';
import { BrowserLogBuffer, BrowserLogEntry, SANDBOX_ERROR_SCRIPT } from '../models/BrowserConsole';
import { BrowserSessionApi, BrowserLogSession } from '../services/BrowserSessionApi';

export class SandboxSession {
  url: string;
  back: () => void = () => {};
  navigate?: (url: string) => void;
  close: () => void = () => {};
  sessionId: string = '';
  api?: BrowserSessionApi;
  sent: (id: string) => void = () => {};

  constructor(url: string) {
    this.url = url;
  }

  open(url: string): void {
    this.url = url;
    this.navigate?.(url);
  }
}

@Component
export struct SandboxView {
  session: SandboxSession = new SandboxSession('');
  english: boolean = false;
  @Prop @Watch('activationChanged') active: boolean = true;
  leave: (close: boolean) => void = () => {};
  external: (url: string) => Promise<void> = async () => {};
  private controller: webview.WebviewController = new webview.WebviewController();
  private mobileAgent: string = '';
  private initialUrl: string = '';
  private logs: BrowserLogBuffer = new BrowserLogBuffer();
  private attached: boolean = false;
  private pendingMessage: string = '';
  @State private address: string = '';
  @State private progress: number = 0;
  @State private desktop: boolean = false;
  @State private finding: boolean = false;
  @State private matches: string = '';
  @State private refreshing: boolean = false;
  @State private consoleOpen: boolean = false;
  @State private entries: BrowserLogEntry[] = [];
  @State private filter: string = '';
  @State private selected: number[] = [];
  @State private description: string = '';
  @State private sessions: BrowserLogSession[] = [];
  @State private target: string = '';
  @State private picking: boolean = false;
  @State private busy: boolean = false;
  @State private atTop: boolean = true;
  private viewWidth: number = 0;
  private touchX: number = 0;
  private touchY: number = 0;
  private touchTime: number = 0;
  private resetHistory: boolean = false;

  aboutToAppear(): void {
    this.initialUrl = this.session.url;
    this.address = this.initialUrl;
    this.session.back = () => {
      if (this.picking) this.picking = false;
      else if (this.consoleOpen) this.consoleOpen = false;
      else if (this.finding) this.closeFind();
      else if (this.controller.accessBackward()) this.controller.backward();
      else this.leave(false);
    };
    this.session.navigate = (url) => {
      if (url !== this.controller.getUrl()) this.controller.loadUrl(url);
    };
    this.session.close = () => {
      this.consoleOpen = false;
      this.picking = false;
      this.logs.clear();
      this.closeFind();
      this.desktop = false;
      this.controller.setCustomUserAgent(this.mobileAgent);
      this.resetHistory = true;
      this.controller.loadUrl('about:blank');
      this.controller.clearHistory();
    };
  }

  aboutToDisappear(): void {
    this.session.navigate = undefined;
    this.session.back = () => {};
    this.session.close = () => {};
    this.attached = false;
  }

  private activationChanged(): void {
    if (!this.attached) return;
    if (this.active) this.controller.onActive();
    else this.controller.onInactive();
  }

  private refreshLogs(): void {
    this.entries = this.logs.list(this.filter);
    this.selected = this.selected.filter((id: number) => this.entries.some((entry: BrowserLogEntry) => entry.id === id));
  }

  private async chooseSession(): Promise<void> {
    if (this.busy || !this.entries.length || !this.session.api) return;
    this.pendingMessage = this.logs.message(this.filter, this.selected, this.description);
    this.busy = true;
    try {
      this.sessions = await this.session.api.sessions();
      if (!this.active) return;
      if (!this.sessions.length) throw new Error('No sessions');
      this.target = this.sessions.some((item: BrowserLogSession) => item.id === this.session.sessionId) ?
        this.session.sessionId : this.sessions[0].id;
      this.picking = true;
    } catch (_) {
      this.failed();
    } finally {
      this.busy = false;
    }
  }

  private async sendLogs(): Promise<void> {
    if (this.busy || !this.session.api || !this.target || !this.active) return;
    this.busy = true;
    try {
      await this.session.api.send(this.target, this.pendingMessage);
      if (!this.active) return;
      this.picking = false;
      this.consoleOpen = false;
      this.session.sent(this.target);
      this.leave(false);
    } catch (_) {
      this.failed();
    } finally {
      this.busy = false;
    }
  }

  private failed(): void {
    this.getUIContext().getPromptAction().showToast({ message: this.english ? 'Unable to open page' : '无法打开页面' });
  }

  private navigate(value: string): void {
    const url = browserUrl(/^https?:\/\//i.test(value) ? value : 'http://' + value);
    if (loopbackUrl(url)) {
      this.controller.loadUrl(url);
      return;
    }
    this.address = this.controller.getUrl();
    if (url) this.external(url).catch(() => this.failed());
    else this.failed();
  }

  private closeFind(): void {
    this.finding = false;
    this.matches = '';
    this.controller.clearMatches();
  }

  /**
   * Clear the sandbox's cache and history.
   *
   * The Web below runs with `incognitoMode: true`: the sandbox's cookies and
   * site storage live in a private profile, separate from the default profile
   * the browser tabs and the workbench share. The process-wide cookie and web
   * storage wipes would clear the default profile as well, signing the
   * workbench out and dropping the shared tabs' logins, so they must not be
   * used here. Only the guest controller's cache and the sandbox's own
   * history/log buffer are cleared; the private profile goes away with the
   * guest WebView when the sandbox is closed.
   */
  private clearSandboxData(): void {
    this.controller.removeCache(true);
    this.resetHistory = true;
    this.controller.clearHistory();
    this.logs.clear();
    this.refreshLogs();
  }

  private async clearData(): Promise<void> {
    const answer = await this.getUIContext().getPromptAction().showDialog({
      title: this.english ? 'Clear browsing data' : '清除浏览数据',
      message: this.english ? 'Clear the sandbox cache, history and console logs? Cookies and site data stay in the private sandbox session and are discarded when it closes.' :
        '清除沙箱的缓存、历史记录和控制台日志？Cookie 与网站数据只存在沙箱隐私会话中，关闭沙箱即丢弃。',
      buttons: [{ text: this.english ? 'Cancel' : '取消', color: '#AAAAAA' },
        { text: this.english ? 'Clear' : '清除', color: '#F36969' }]
    });
    if (answer.index !== 1 || !this.session.navigate) return;
    this.clearSandboxData();
    // `onPageEnd` applies the pending history reset once the clear has landed,
    // and the navigation below is what makes it fire: clearing and refreshing
    // back-to-back used to race the history commit. Navigate to `about:blank`
    // (the console keeps listening) instead of a bare refresh.
    this.controller.loadUrl('about:blank');
  }

  @Builder
  tool(icon: Resource, label: string, action: () => void, tint: string = '#D5C4A1',
    enabled: boolean = true, size: number = 36) {
    Button({ type: ButtonType.Normal }) {
      SymbolGlyph(icon).fontSize(size === 28 ? 18 : 21).fontColor([tint])
    }.width(size).height(size).backgroundColor(Color.Transparent).accessibilityText(label)
      .enabled(enabled).opacity(enabled ? 1 : 0.35).onClick(action)
  }

  @Builder
  filterTab(label: string, value: string, tint: string) {
    Button(label, { type: ButtonType.Normal }).layoutWeight(1).height(32).fontSize(13)
      .fontColor(tint).backgroundColor(Color.Transparent).borderRadius(0)
      .border({ width: { bottom: this.filter === value ? 2 : 0 }, color: '#FE8019' })
      .onClick(() => {
        this.filter = value;
        this.selected = [];
        this.refreshLogs();
      })
  }

  @Builder
  menu() {
    Menu() {
      MenuItem({ content: this.english ? 'Console log' : '控制台日志' }).onClick(() => {
        this.picking = false;
        this.refreshLogs();
        this.consoleOpen = true;
      })
      MenuItem({ content: this.english ? 'Back' : '后退' }).enabled(this.controller.accessBackward())
        .onClick(() => this.controller.backward())
      MenuItem({ content: this.english ? 'Forward' : '前进' }).enabled(this.controller.accessForward())
        .onClick(() => this.controller.forward())
      MenuItem({ content: this.english ? 'Desktop site' : '桌面模式' }).selected(this.desktop).onClick(() => {
        this.desktop = !this.desktop;
        this.controller.setCustomUserAgent(this.desktop ?
          'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36' :
          this.mobileAgent);
        this.controller.refresh();
      })
      MenuItem({ content: this.english ? 'Find in page' : '页内查找' }).onClick(() => { this.finding = true; })
      MenuItem({ content: this.english ? 'Clear browsing data' : '清除浏览数据' })
        .onClick(() => this.clearData().catch(() => this.failed()))
      MenuItem({ content: this.english ? 'Close' : '关闭' }).onClick(() => this.leave(true))
    }
  }

  @Builder
  consoleSheet() {
    Column() {
      Row({ space: 4 }) {
        Text(this.english ? 'Console log' : '控制台日志').layoutWeight(1).fontSize(15)
          .fontColor('#EBDBB2').fontWeight(FontWeight.Bold)
        this.tool($r('sys.symbol.checkmark'), this.english ? 'Select all' : '全选', () => {
          this.selected = this.selected.length === this.entries.length ? [] :
            this.entries.map((entry: BrowserLogEntry) => entry.id);
        }, '#FE8019', !this.picking && this.entries.length > 0, 28)
        this.tool($r('sys.symbol.trash'), this.english ? 'Clear' : '清空', () => {
          this.logs.clear();
          this.refreshLogs();
        }, '#D5C4A1', !this.picking, 28)
        this.tool($r('sys.symbol.xmark'), this.english ? 'Close' : '关闭', () => { this.consoleOpen = false; },
          '#D5C4A1', true, 28)
      }.width('100%').height(36).padding({ left: 12, right: 8 })
      if (this.picking) {
        List() {
          ForEach(this.sessions, (item: BrowserLogSession) => {
            ListItem() {
              Row() {
                Radio({ value: item.id, group: 'sandbox-session' }).checked(this.target === item.id)
                  .onChange((checked) => { if (checked) this.target = item.id; })
                Text((item.title || item.id) + (item.running ? ' …' : '')).layoutWeight(1).maxLines(2)
              }.width('100%').padding(8).onClick(() => { this.target = item.id; })
            }
          }, (item: BrowserLogSession) => item.id)
        }.layoutWeight(1)
        Row({ space: 12 }) {
          Button(this.english ? 'Cancel' : '取消').enabled(!this.busy).onClick(() => { this.picking = false; })
          Button(this.english ? 'Send' : '发送').enabled(!this.busy).onClick(() => { void this.sendLogs(); })
        }
      } else {
        Row() {
          this.filterTab(this.english ? 'All' : '全部', '', '#EBDBB2')
          this.filterTab(this.english ? 'Error' : '错误', 'E', '#FB4934')
          this.filterTab(this.english ? 'Warn' : '警告', 'W', '#FABD2F')
          this.filterTab(this.english ? 'Log' : '日志', 'D', '#D5C4A1')
        }.width('100%').height(32)
        if (this.entries.length === 0) {
          Text(this.english ? 'No logs' : '暂无日志').fontSize(14).fontColor('#7C6F64')
            .layoutWeight(1).width('100%').textAlign(TextAlign.Center)
        } else {
          List() {
          ForEach(this.entries, (entry: BrowserLogEntry) => {
            ListItem() {
              Row({ space: 4 }) {
                Checkbox().width(20).height(20).selectedColor('#FE8019')
                  .select(this.selected.includes(entry.id)).onChange((checked) => {
                  this.selected = checked ? this.selected.concat(entry.id) :
                    this.selected.filter((id: number) => id !== entry.id);
                })
                Text(`[${entry.time}] ${entry.level} ${entry.text}`).layoutWeight(1)
                  .fontFamily('monospace').fontSize(12).copyOption(CopyOptions.LocalDevice)
                  .fontColor(entry.level === 'E' ? '#FB4934' : entry.level === 'W' ? '#FABD2F' : '#D5C4A1')
              }.width('100%').padding({ top: 4, bottom: 4, left: 8, right: 8 })
            }
          }, (entry: BrowserLogEntry) => String(entry.id))
          }.layoutWeight(1).width('100%')
        }
        Divider().color('#3C3836').strokeWidth(1)
        Row({ space: 4 }) {
          TextArea({ text: this.description, placeholder: this.english ? 'Description' : '问题描述' })
            .layoutWeight(1).height(48).maxLength(2000).fontSize(14).fontColor('#EBDBB2')
            .backgroundColor('#282828').borderRadius(4).padding(8)
            .onChange((value) => { this.description = value; })
          if (this.description) {
            this.tool($r('sys.symbol.xmark'), this.english ? 'Clear description' : '清空描述',
              () => { this.description = ''; }, '#D5C4A1', true, 28)
          }
          this.tool($r('sys.symbol.paperplane'), this.english ? 'Send to session' : '发送到会话', () => {
            void this.chooseSession();
          }, '#FE8019', !this.busy && this.entries.length > 0)
        }.width('100%').padding({ left: 8, right: 8, top: 4, bottom: 6 })
      }
    }.width('100%').height('100%').backgroundColor('#1D2021')
  }

  build() {
    Column() {
      Row() {
        this.tool($r('sys.symbol.house'), this.english ? 'Home' : '返回工作台', () => this.leave(false))
        TextInput({ text: this.address }).layoutWeight(1).height(30).padding({ left: 8, right: 8 })
          .backgroundColor('#282828').fontColor('#EBDBB2').fontFamily('monospace').fontSize(12)
          .margin({ left: 4, right: 4 })
          .border({ width: 1, color: '#3C3836', radius: 4 }).selectAll(true).enterKeyType(EnterKeyType.Go)
          .onChange((value) => { this.address = value; }).onSubmit(() => this.navigate(this.address.trim()))
        this.tool($r('sys.symbol.arrow_clockwise'), this.english ? 'Refresh' : '刷新', () => this.controller.refresh())
        Button({ type: ButtonType.Normal }) {
          SymbolGlyph($r('sys.symbol.more')).fontSize(21).fontColor(['#D5C4A1']).rotate({ angle: 90 })
        }.width(36).height(36).backgroundColor(Color.Transparent).accessibilityText(this.english ? 'More' : '更多')
          .bindMenu(this.menu)
      }.width('100%').height(44).padding({ left: 4, right: 4 })
      if (this.progress < 100) {
        Progress({ value: this.progress, total: 100 }).width('100%').height(2).color('#FE8019')
      }
      if (this.finding) {
        Row({ space: 4 }) {
          TextInput({ placeholder: this.english ? 'Find in page' : '页内查找' }).layoutWeight(1).height(30)
            .backgroundColor('#282828').fontColor('#EBDBB2').borderRadius(4).padding({ left: 8, right: 8 })
            .fontSize(13).defaultFocus(true).enterKeyType(EnterKeyType.Search)
            .onChange((value) => {
              if (value) this.controller.searchAllAsync(value);
              else {
                this.controller.clearMatches();
                this.matches = '';
              }
            }).onSubmit(() => this.controller.searchNext(true))
          Text(this.matches).fontColor('#D5C4A1').fontSize(12)
          this.tool($r('sys.symbol.chevron_up'), this.english ? 'Previous' : '上一个', () => this.controller.searchNext(false))
          this.tool($r('sys.symbol.chevron_down'), this.english ? 'Next' : '下一个', () => this.controller.searchNext(true))
          this.tool($r('sys.symbol.xmark'), this.english ? 'Close find' : '关闭查找', () => this.closeFind())
        }.width('100%').height(40).padding({ left: 8, right: 4 })
      }
      Refresh({ refreshing: $$this.refreshing }) {
        Web({ src: this.initialUrl, controller: this.controller, incognitoMode: true })
          .javaScriptAccess(true).domStorageAccess(true).fileAccess(false).mixedMode(MixedMode.All).zoomAccess(true)
          .javaScriptOnDocumentStart([{ script: SANDBOX_ERROR_SCRIPT, scriptRules: ['*'] }])
          .multiWindowAccess(false).allowWindowOpenMethod(false)
          .onControllerAttached(() => {
            this.attached = true;
            this.mobileAgent = this.controller.getUserAgent() + ' ClawBench-Browser/1.0';
            this.controller.setCustomUserAgent(this.mobileAgent);
            this.activationChanged();
          })
          .onLoadIntercept((event) => {
            if (!event || !event.data.isMainFrame()) return false;
            const url = event.data.getRequestUrl();
            if (url === 'about:blank') return false;
            if (loopbackUrl(url)) return false;
            if (browserUrl(url)) this.external(url).catch(() => this.failed());
            return true;
          })
          .onPermissionRequest((event) => event?.request.deny())
          .onPageBegin((event) => {
            if (event && loopbackUrl(event.url)) this.address = event.url;
          })
          .onNavigationEntryCommitted((event) => {
            if (event.isMainFrame && loopbackUrl(event.url)) this.address = event.url;
          })
          .onProgressChange((event) => { this.progress = event?.newProgress ?? 100; })
          .onPageEnd(() => {
            const url = browserUrl(this.controller.getUrl());
            if (loopbackUrl(url)) this.address = url;
            if (this.resetHistory) {
              this.controller.clearHistory();
              this.resetHistory = false;
            }
            this.refreshing = false;
          })
          .onErrorReceive((event) => {
            if (event?.request.isMainFrame()) {
              this.refreshing = false;
              this.failed();
            }
          })
          .onConsole((event) => {
            if (event) {
              const level = event.message.getMessageLevel();
              this.logs.add(level === MessageLevel.Error ? 'E' : level === MessageLevel.Warn ? 'W' : 'D',
                event.message.getMessage(), event.message.getSourceId() + ':' + event.message.getLineNumber());
              if (this.consoleOpen && !this.picking) this.refreshLogs();
            }
            return true;
          })
          .onSearchResultReceive((event) => {
            if (event?.isDoneCounting) this.matches = event.numberOfMatches > 0 ?
              `${event.activeMatchOrdinal + 1}/${event.numberOfMatches}` : '0';
          })
          .onScroll((event) => { this.atTop = event.yOffset <= 0; })
          .onTouch((event) => {
            if (!event.touches.length && !event.changedTouches.length) return;
            const point = event.touches[0] || event.changedTouches[0];
            if (event.type === TouchType.Down) {
              this.touchX = point.x;
              this.touchY = point.y;
              this.touchTime = Date.now();
            } else if (event.type === TouchType.Up && Date.now() - this.touchTime < 600) {
              const dx = point.x - this.touchX;
              if (Math.abs(dx) < 60 || Math.abs(dx) < Math.abs(point.y - this.touchY) * 1.5) return;
              if (this.touchX < this.viewWidth * 0.15 && dx > 0 && this.controller.accessBackward()) this.controller.backward();
              else if (this.touchX > this.viewWidth * 0.85 && dx < 0 && this.controller.accessForward()) this.controller.forward();
            }
          })
          .onAreaChange((_, area) => { this.viewWidth = Number(area.width); })
          .width('100%').height('100%')
      }.layoutWeight(1).width('100%').pullToRefresh(this.atTop).onRefreshing(() => this.controller.refresh())
    }.width('100%').height('100%').backgroundColor('#1D2021')
      .bindSheet($$this.consoleOpen, this.consoleSheet(), { height: SheetSize.LARGE, showClose: false })
  }
}
