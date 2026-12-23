package com.clawbench.app;

import android.content.Context;
import android.hardware.usb.UsbDevice;
import android.hardware.usb.UsbDeviceConnection;
import android.hardware.usb.UsbManager;

import com.hoho.android.usbserial.driver.UsbSerialDriver;
import com.hoho.android.usbserial.driver.UsbSerialPort;
import com.hoho.android.usbserial.driver.UsbSerialProber;

import org.json.JSONObject;
import org.junit.Test;
import org.mockito.MockedStatic;

import java.io.IOException;
import java.util.Arrays;
import java.util.Collections;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertSame;
import static org.junit.Assert.fail;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyInt;
import static org.mockito.Mockito.doThrow;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.mockStatic;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

/**
 * SerialStream 的纯逻辑与错误码映射。
 *
 * 真 USB 芯片不在单测里；这里用 mock 的 UsbManager / UsbSerialDriver / UsbSerialPort
 * 钉住设计文档里的闭集错误码（serial_not_found / serial_no_permission /
 * serial_io_error / serial_params_invalid），以及「失败时必须关掉已打开的
 * USB 连接」这类不写就会泄漏资源的规则。
 */
public class SerialStreamTest {

    private static Context ctxWith(UsbManager manager) {
        Context ctx = mock(Context.class);
        when(ctx.getSystemService(Context.USB_SERVICE)).thenReturn(manager);
        return ctx;
    }

    private static UsbSerialProber proberWith(UsbSerialDriver... drivers) {
        UsbSerialProber prober = mock(UsbSerialProber.class);
        when(prober.findAllDrivers(any())).thenReturn(Arrays.asList(drivers));
        return prober;
    }

    private static void stubProber(MockedStatic<UsbSerialProber> st, UsbSerialDriver... drivers) {
        UsbSerialProber prober = proberWith(drivers);
        st.when(UsbSerialProber::getDefaultProber).thenReturn(prober);
    }

    private static UsbSerialDriver driver(UsbDevice dev, UsbSerialPort port) {
        UsbSerialDriver d = mock(UsbSerialDriver.class);
        when(d.getDevice()).thenReturn(dev);
        when(d.getPorts()).thenReturn(Collections.singletonList(port));
        return d;
    }

    private static UsbDevice device(int vid, int pid) {
        UsbDevice dev = mock(UsbDevice.class);
        when(dev.getVendorId()).thenReturn(vid);
        when(dev.getProductId()).thenReturn(pid);
        return dev;
    }

    private static JSONObject usbParams(int vid, int pid, String parity) throws Exception {
        JSONObject usb = new JSONObject();
        usb.put("vid", vid);
        usb.put("pid", pid);
        usb.put("serial", "SN1");
        JSONObject p = new JSONObject();
        p.put("usb", usb);
        p.put("baud", 9600);
        p.put("data_bits", 7);
        p.put("stop_bits", 2);
        p.put("parity", parity);
        return p;
    }

    @Test
    public void openWithoutUsbServiceReportsNotFound() {
        Context ctx = ctxWith(null);
        try {
            SerialStream.open(ctx, new JSONObject());
            fail("expected SerialException");
        } catch (SerialStream.SerialException e) {
            assertEquals(SerialStream.ERR_NOT_FOUND, e.code);
            assertNotNull(e.getMessage());
        }
    }

    @Test
    public void openWithNoChipsReportsNotFound() {
        UsbManager manager = mock(UsbManager.class);
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st);
            try {
                SerialStream.open(ctxWith(manager), new JSONObject());
                fail("expected SerialException");
            } catch (SerialStream.SerialException e) {
                assertEquals(SerialStream.ERR_NOT_FOUND, e.code);
            }
        }
    }

    @Test
    public void openRejectsChipThatDoesNotMatchVidPid() throws Exception {
        UsbManager manager = mock(UsbManager.class);
        UsbDevice dev = device(0x1a86, 0x7523);
        UsbSerialPort port = mock(UsbSerialPort.class);
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st, driver(dev, port));
            try {
                SerialStream.open(ctxWith(manager), usbParams(0x0403, 0x6001, "none"));
                fail("expected SerialException");
            } catch (SerialStream.SerialException e) {
                assertEquals(SerialStream.ERR_NOT_FOUND, e.code);
            }
        }
    }

    @Test
    public void openWithoutPermissionReportsNoPermission() throws Exception {
        UsbManager manager = mock(UsbManager.class);
        UsbDevice dev = device(0x1a86, 0x7523);
        UsbSerialPort port = mock(UsbSerialPort.class);
        when(manager.hasPermission(dev)).thenReturn(false);
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st, driver(dev, port));
            try {
                SerialStream.open(ctxWith(manager), usbParams(0x1a86, 0x7523, "even"));
                fail("expected SerialException");
            } catch (SerialStream.SerialException e) {
                assertEquals(SerialStream.ERR_PERMISSION, e.code);
            }
        }
    }

    @Test
    public void openWhenDeviceConnectionIsNullReportsNoPermission() throws Exception {
        UsbManager manager = mock(UsbManager.class);
        UsbDevice dev = device(0x1a86, 0x7523);
        UsbSerialPort port = mock(UsbSerialPort.class);
        when(manager.hasPermission(dev)).thenReturn(true);
        when(manager.openDevice(dev)).thenReturn(null);
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st, driver(dev, port));
            try {
                SerialStream.open(ctxWith(manager), usbParams(0x1a86, 0x7523, "odd"));
                fail("expected SerialException");
            } catch (SerialStream.SerialException e) {
                assertEquals(SerialStream.ERR_PERMISSION, e.code);
            }
        }
    }

    @Test
    public void openMapsIOExceptionToIoErrorAndClosesConnection() throws Exception {
        UsbManager manager = mock(UsbManager.class);
        UsbDevice dev = device(0x1a86, 0x7523);
        UsbSerialPort port = mock(UsbSerialPort.class);
        UsbDeviceConnection conn = mock(UsbDeviceConnection.class);
        when(manager.hasPermission(dev)).thenReturn(true);
        when(manager.openDevice(dev)).thenReturn(conn);
        doThrow(new IOException("bus busy")).when(port).open(conn);
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st, driver(dev, port));
            try {
                SerialStream.open(ctxWith(manager), usbParams(0x1a86, 0x7523, "none"));
                fail("expected SerialException");
            } catch (SerialStream.SerialException e) {
                assertEquals(SerialStream.ERR_IO, e.code);
            }
        }
        verify(conn).close();
    }

    @Test
    public void openMapsRuntimeExceptionToInvalidParamsAndClosesConnection() throws Exception {
        UsbManager manager = mock(UsbManager.class);
        UsbDevice dev = device(0x1a86, 0x7523);
        UsbSerialPort port = mock(UsbSerialPort.class);
        UsbDeviceConnection conn = mock(UsbDeviceConnection.class);
        when(manager.hasPermission(dev)).thenReturn(true);
        when(manager.openDevice(dev)).thenReturn(conn);
        doThrow(new IllegalArgumentException("bad baud")).when(port)
                .setParameters(anyInt(), anyInt(), anyInt(), anyInt());
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st, driver(dev, port));
            try {
                SerialStream.open(ctxWith(manager), usbParams(0x1a86, 0x7523, "even"));
                fail("expected SerialException");
            } catch (SerialStream.SerialException e) {
                assertEquals(SerialStream.ERR_PARAMS, e.code);
            }
        }
        verify(conn).close();
    }

    @Test
    public void openSuccessUsesDefaultParamsWhenAbsentAndHandleClosesBoth() throws Exception {
        UsbManager manager = mock(UsbManager.class);
        UsbDevice dev = device(0x10c4, 0xea60);
        UsbSerialPort port = mock(UsbSerialPort.class);
        UsbDeviceConnection conn = mock(UsbDeviceConnection.class);
        when(manager.hasPermission(dev)).thenReturn(true);
        when(manager.openDevice(dev)).thenReturn(conn);
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st, driver(dev, port));
            SerialStream.Handle handle = SerialStream.open(ctxWith(manager), new JSONObject());
            assertNotNull(handle);
            assertSame(port, handle.port);
            verify(port).setParameters(115200, 8, 1, UsbSerialPort.PARITY_NONE);
            handle.close();
            verify(port).close();
            verify(conn).close();
        }
    }

    @Test
    public void openSuccessEvenAndOddParityAndCloseSwallowsExceptions() throws Exception {
        for (String parity : new String[]{"even", "odd"}) {
            UsbManager manager = mock(UsbManager.class);
            UsbDevice dev = device(0x10c4, 0xea60);
            UsbSerialPort port = mock(UsbSerialPort.class);
            UsbDeviceConnection conn = mock(UsbDeviceConnection.class);
            when(manager.hasPermission(dev)).thenReturn(true);
            when(manager.openDevice(dev)).thenReturn(conn);
            doThrow(new IOException("gone")).when(port).close();
            doThrow(new RuntimeException("gone")).when(conn).close();
            try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
                stubProber(st, driver(dev, port));
                SerialStream.Handle handle = SerialStream.open(
                        ctxWith(manager), usbParams(0x10c4, 0xea60, parity));
                int want = "even".equals(parity) ? UsbSerialPort.PARITY_EVEN : UsbSerialPort.PARITY_ODD;
                verify(port).setParameters(9600, 7, 2, want);
                handle.close();
            }
        }
    }

    @Test
    public void findDeviceReturnsNullWithoutUsbServiceOrChip() throws Exception {
        assertNull(SerialStream.findDevice(ctxWith(null), new JSONObject()));

        UsbManager manager = mock(UsbManager.class);
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st);
            assertNull(SerialStream.findDevice(ctxWith(manager), null));
            assertNull(SerialStream.findDevice(ctxWith(manager), new JSONObject()));
        }
    }

    @Test
    public void findDeviceMatchesVidPidAndSkipsNonMatchingChip() throws Exception {
        UsbManager manager = mock(UsbManager.class);
        UsbDevice other = device(0x1a86, 0x7523);
        UsbDevice wanted = device(0x0403, 0x6001);
        UsbSerialPort port = mock(UsbSerialPort.class);
        try (MockedStatic<UsbSerialProber> st = mockStatic(UsbSerialProber.class)) {
            stubProber(st, driver(other, port), driver(wanted, port));
            JSONObject p = new JSONObject();
            JSONObject usb = new JSONObject();
            usb.put("vid", 0x0403);
            usb.put("pid", 0x6001);
            p.put("usb", usb);
            assertSame(wanted, SerialStream.findDevice(ctxWith(manager), p));

            JSONObject noMatch = new JSONObject();
            JSONObject usb2 = new JSONObject();
            usb2.put("vid", 0x1234);
            usb2.put("pid", 0x5678);
            noMatch.put("usb", usb2);
            assertNull(SerialStream.findDevice(ctxWith(manager), noMatch));
        }
    }

    @Test
    public void serialExceptionCarriesCodeAndMessage() {
        SerialStream.SerialException e = new SerialStream.SerialException(SerialStream.ERR_BUSY, "busy");
        assertEquals(SerialStream.ERR_BUSY, e.code);
        assertEquals("busy", e.getMessage());
        assertFalse(SerialStream.ERR_NOT_FOUND.isEmpty());
    }
}
