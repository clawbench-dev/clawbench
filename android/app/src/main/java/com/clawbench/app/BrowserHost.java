package com.clawbench.app;

import android.widget.FrameLayout;

/**
 * 托管 {@link EmbeddedBrowser} 的那一页要提供的东西。
 *
 * 以前只有 MainActivity 一个宿主（网页是盖在主界面上的原生视图）；改成独立
 * 页面后，BrowserActivity 也要托管同一套标签/网页管理，所以把宿主收成一个
 * 接口，而不是让 EmbeddedBrowser 只认 MainActivity。
 */
interface BrowserHost {

    /** 放网页视图的容器（浏览器页面里就是网页区那块）。 */
    FrameLayout browserRootContainer();

    /** 把一个标签的状态推给宿主（JSON 字符串，字段见 EmbeddedBrowser.stateJson）。 */
    void dispatchBrowserState(String stateJson);

    /** 把一次异步请求（执行脚本 / 截图）的结果交回宿主。 */
    void dispatchBrowserResult(String reqId, String payloadJson);
}
