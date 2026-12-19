package com.clawbench.app;

import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;

/**
 * 网页里点下载时，文件名怎么取。
 *
 * 以前浏览器页面**没有装下载监听**，点下载链接什么都不会发生；装上之后还差
 * 这一步：文件名取错（比如把 {@code ?a=1&b=2} 一起当文件名）下载下来的东西
 * 没法用。用 Robolectric 是因为 Url.decode 走 android.net.Uri。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class BrowserDownloadsTest {

    @Test
    public void prefersTheContentDispositionFilename() {
        assertEquals("report.pdf", BrowserDownloads.fileNameFrom(
                "https://a.test/download?id=1", "attachment; filename=\"report.pdf\""));
    }

    @Test
    public void decodesTheRfc5987FilenameFirst() {
        assertEquals("报告 2026.pdf", BrowserDownloads.fileNameFrom(
                "https://a.test/download",
                "attachment; filename=\"fallback.pdf\"; filename*=UTF-8''%E6%8A%A5%E5%91%8A%202026.pdf"));
    }

    @Test
    public void fallsBackToTheLastPathSegmentWithoutQueryOrFragment() {
        assertEquals("file.zip", BrowserDownloads.fileNameFrom(
                "https://a.test/files/file.zip?token=abc#frag", null));
    }

    @Test
    public void decodesPercentEscapesInThePath() {
        assertEquals("报告.pdf", BrowserDownloads.fileNameFrom(
                "https://a.test/%E6%8A%A5%E5%91%8A.pdf", ""));
    }

    @Test
    public void fallsBackToDownloadWhenThereIsNoPath() {
        assertEquals("download", BrowserDownloads.fileNameFrom("https://a.test/", null));
        assertEquals("download", BrowserDownloads.fileNameFrom("", null));
    }

    @Test
    public void nullContentDispositionIsSafe() {
        assertEquals("a.txt", BrowserDownloads.fileNameFrom("https://a.test/a.txt", null));
    }

    @Test
    public void aServerSuppliedNameCannotEscapeTheDownloadFolder() {
        // 名字是对方站点给的：`../x` 拼进 "ClawBench/" 就是 ClawBench/../x。
        // 清洗把分隔符换成下划线之后 `..` 只是个普通名字（没有分隔符就拼不出路径），
        // 所以这里断言的是「结果里没有任何分隔符」，不是具体那几个字。
        String escaped = BrowserDownloads.fileNameFrom(
                "https://a.test/download", "attachment; filename=\"../x\"");
        assertFalse("不能留下路径分隔符：" + escaped, escaped.contains("/"));
        assertFalse("不能留下路径分隔符：" + escaped, escaped.contains("\\"));
        assertEquals("a_b.txt", BrowserDownloads.fileNameFrom(
                "https://a.test/download", "attachment; filename=\"a/b.txt\""));
    }

    @Test
    public void sanitizeReplacesSeparatorsAndIllegalCharacters() {
        assertEquals("a_b_c_d", BrowserDownloads.sanitize("a/b\\c:d"));
        assertEquals("download", BrowserDownloads.sanitize(".."));
        assertEquals("download", BrowserDownloads.sanitize("."));
        assertEquals("download", BrowserDownloads.sanitize("   "));
        assertEquals("download", BrowserDownloads.sanitize(null));
    }

    @Test
    public void sanitizeTruncatesAnOverlongName() {
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < 500; i++) sb.append('a');
        assertEquals(200, BrowserDownloads.sanitize(sb.toString()).length());
    }
}
