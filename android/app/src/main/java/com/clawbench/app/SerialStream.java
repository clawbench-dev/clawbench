package com.clawbench.app;

import android.content.Context;
import android.hardware.usb.UsbDevice;
import android.hardware.usb.UsbDeviceConnection;
import android.hardware.usb.UsbManager;

import com.hoho.android.usbserial.driver.UsbSerialDriver;
import com.hoho.android.usbserial.driver.UsbSerialPort;
import com.hoho.android.usbserial.driver.UsbSerialProber;

import org.json.JSONObject;

import java.io.IOException;
import java.util.HashMap;
import java.util.List;

/**
 * Reads a USB-serial line plugged into the phone (docs/plans/2026-12-21-device-serial-stream-design.md
 * §4.3): the Android half of the serial data plane.
 *
 * <p>Android has no stable /dev path for a USB chip, so the port is located by
 * the USB triple the server sends in the open frame (VID/PID, optionally a
 * serial number). The chip itself (CH340 / CP210x / FTDI / PL2303) is driven by
 * usb-serial-for-android.
 *
 * <p>The error codes mirror the design's closed set so the server/UI can say
 * what actually went wrong instead of "could not open":
 * serial_busy / serial_not_found / serial_no_permission / serial_params_invalid
 * / serial_io_error.
 */
public final class SerialStream {

    private static final String TAG = "SerialStream";

    /** The design's serial error codes (design §4.4). */
    public static final String ERR_BUSY = "serial_busy";
    public static final String ERR_NOT_FOUND = "serial_not_found";
    public static final String ERR_PERMISSION = "serial_no_permission";
    public static final String ERR_PARAMS = "serial_params_invalid";
    public static final String ERR_IO = "serial_io_error";

    private SerialStream() {}

    /** Thrown with one of the design's serial error codes. */
    public static final class SerialException extends Exception {
        public final String code;

        public SerialException(String code, String message) {
            super(message);
            this.code = code;
        }
    }

    /** One open serial port plus the USB connection that owns it. */
    public static final class Handle {
        public final UsbSerialPort port;
        private final UsbDeviceConnection connection;

        Handle(UsbSerialPort port, UsbDeviceConnection connection) {
            this.port = port;
            this.connection = connection;
        }

        public void close() {
            try {
                port.close();
            } catch (Exception ignored) {
            }
            try {
                connection.close();
            } catch (Exception ignored) {
            }
        }
    }

    /**
     * Open the serial port described by the open-frame params
     * ({@code port} may be empty on Android; {@code usb:{vid,pid,serial}} is the
     * locator).
     */
    public static Handle open(Context ctx, JSONObject params) throws SerialException {
        UsbManager manager = (UsbManager) ctx.getSystemService(Context.USB_SERVICE);
        if (manager == null) {
            throw new SerialException(ERR_NOT_FOUND, "no USB service on this device");
        }
        int vid = 0, pid = 0;
        String serial = "";
        JSONObject usb = params.optJSONObject("usb");
        if (usb != null) {
            vid = usb.optInt("vid", 0);
            pid = usb.optInt("pid", 0);
            serial = usb.optString("serial", "");
        }

        List<UsbSerialDriver> drivers = UsbSerialProber.getDefaultProber().findAllDrivers(manager);
        if (drivers.isEmpty()) {
            throw new SerialException(ERR_NOT_FOUND, "no USB-serial chip found");
        }
        UsbSerialDriver chosen = null;
        for (UsbSerialDriver d : drivers) {
            UsbDevice dev = d.getDevice();
            if (vid != 0 && dev.getVendorId() != vid) continue;
            if (pid != 0 && dev.getProductId() != pid) continue;
            chosen = d;
            break;
        }
        if (chosen == null) {
            throw new SerialException(ERR_NOT_FOUND, "no matching USB-serial chip (vid/pid)");
        }
        if (!manager.hasPermission(chosen.getDevice())) {
            // The system prompt is raised by the activity (see requestPermission);
            // by the time an open is attempted without it, the answer is "no
            // permission", not "not found".
            throw new SerialException(ERR_PERMISSION, "USB permission not granted");
        }
        UsbDeviceConnection conn = manager.openDevice(chosen.getDevice());
        if (conn == null) {
            throw new SerialException(ERR_PERMISSION, "cannot open the USB device (permission revoked?)");
        }

        UsbSerialPort port = chosen.getPorts().get(0);
        int baud = params.optInt("baud", 115200);
        int dataBits = params.optInt("data_bits", 8);
        int stopBits = params.optInt("stop_bits", 1);
        int parity = parityOf(params.optString("parity", "none"));
        try {
            port.open(conn);
            port.setParameters(baud, dataBits, stopBits, parity);
            // Exclusive: a port already opened elsewhere fails at open() above.
        } catch (IOException e) {
            conn.close();
            throw new SerialException(ERR_IO, "cannot open the serial port: " + e.getMessage());
        } catch (RuntimeException e) {
            conn.close();
            throw new SerialException(ERR_PARAMS, "bad serial parameters: " + e.getMessage());
        }
        return new Handle(port, conn);
    }

    private static int parityOf(String p) {
        if ("even".equals(p)) return UsbSerialPort.PARITY_EVEN;
        if ("odd".equals(p)) return UsbSerialPort.PARITY_ODD;
        return UsbSerialPort.PARITY_NONE;
    }

    /**
     * Locate a USB-serial device for the permission prompt: returns the first
     * matching driver's device, or null when none is plugged in.
     */
    public static UsbDevice findDevice(Context ctx, JSONObject params) {
        UsbManager manager = (UsbManager) ctx.getSystemService(Context.USB_SERVICE);
        if (manager == null) return null;
        int vid = 0, pid = 0;
        JSONObject usb = params != null ? params.optJSONObject("usb") : null;
        if (usb != null) {
            vid = usb.optInt("vid", 0);
            pid = usb.optInt("pid", 0);
        }
        List<UsbSerialDriver> drivers = UsbSerialProber.getDefaultProber().findAllDrivers(manager);
        for (UsbSerialDriver d : drivers) {
            UsbDevice dev = d.getDevice();
            if (vid != 0 && dev.getVendorId() != vid) continue;
            if (pid != 0 && dev.getProductId() != pid) continue;
            return dev;
        }
        return null;
    }
}
