package com.clawbench.app;

import org.junit.Test;

import static org.junit.Assert.assertEquals;

/**
 * 地址栏输入 → 网址。与前端 {@code web/src/utils/browserAddress.ts} 同一套口径。
 *
 * 以前安卓这边只有一句「没写 http:// 就补上」：用户输「天气」会被当成主机名，
 * 打开一个不存在的站。下面钉的就是这件事。
 */
public class BrowserAddressTest {

    @Test
    public void keepsAnExplicitSchemeAsIs() {
        assertEquals("http://localhost:3000/", BrowserAddress.normalize("http://localhost:3000/"));
        assertEquals("https://example.com/a?b=1", BrowserAddress.normalize("https://example.com/a?b=1"));
    }

    @Test
    public void treatsTextWithSpacesAsASearch() {
        assertEquals(BrowserAddress.SEARCH_BASE_URL + "weather%20tomorrow",
                BrowserAddress.normalize("weather tomorrow"));
    }

    @Test
    public void localAndPrivateHostsGetHttp() {
        assertEquals("http://localhost:3000", BrowserAddress.normalize("localhost:3000"));
        assertEquals("http://127.0.0.1:5173/a", BrowserAddress.normalize("127.0.0.1:5173/a"));
        assertEquals("http://192.168.1.10:8080", BrowserAddress.normalize("192.168.1.10:8080"));
        assertEquals("http://10.0.0.5/", BrowserAddress.normalize("10.0.0.5/"));
    }

    @Test
    public void hostWithPortButNoDotGetsHttp() {
        assertEquals("http://myhost:8080", BrowserAddress.normalize("myhost:8080"));
    }

    @Test
    public void looksLikeADomainGetsHttps() {
        assertEquals("https://example.com", BrowserAddress.normalize("example.com"));
        assertEquals("https://example.com/a?b=1", BrowserAddress.normalize("example.com/a?b=1"));
    }

    @Test
    public void aSingleWordIsASearch() {
        assertEquals(BrowserAddress.SEARCH_BASE_URL + "%E5%A4%A9%E6%B0%94",
                BrowserAddress.normalize("天气"));
    }

    @Test
    public void emptyInputStaysEmpty() {
        assertEquals("", BrowserAddress.normalize(""));
        assertEquals("", BrowserAddress.normalize("   "));
        assertEquals("", BrowserAddress.normalize(null));
    }

    @Test
    public void searchUrlEncodesTheQuery() {
        assertEquals(BrowserAddress.SEARCH_BASE_URL + "a%20b", BrowserAddress.searchUrlFor(" a b "));
    }
}
