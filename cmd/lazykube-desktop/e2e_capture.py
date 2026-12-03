import ctypes
import ctypes.util
import struct
import sys
import zlib

x = ctypes.CDLL(ctypes.util.find_library("X11"))
x.XOpenDisplay.argtypes = [ctypes.c_char_p]
x.XOpenDisplay.restype = ctypes.c_void_p
x.XGetGeometry.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.POINTER(ctypes.c_ulong), ctypes.POINTER(ctypes.c_int), ctypes.POINTER(ctypes.c_int), ctypes.POINTER(ctypes.c_uint), ctypes.POINTER(ctypes.c_uint), ctypes.POINTER(ctypes.c_uint), ctypes.POINTER(ctypes.c_uint)]
x.XGetImage.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_int, ctypes.c_uint, ctypes.c_uint, ctypes.c_ulong, ctypes.c_int]
x.XGetImage.restype = ctypes.c_void_p
x.XGetPixel.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int]
x.XGetPixel.restype = ctypes.c_ulong
x.XDestroyImage.argtypes = [ctypes.c_void_p]
x.XCloseDisplay.argtypes = [ctypes.c_void_p]

display = x.XOpenDisplay(None)
if not display:
    raise SystemExit("XOpenDisplay failed")
root = ctypes.c_ulong()
left = ctypes.c_int()
top = ctypes.c_int()
width = ctypes.c_uint()
height = ctypes.c_uint()
border = ctypes.c_uint()
depth = ctypes.c_uint()
window = int(sys.argv[1], 0)
if not x.XGetGeometry(display, window, ctypes.byref(root), ctypes.byref(left), ctypes.byref(top), ctypes.byref(width), ctypes.byref(height), ctypes.byref(border), ctypes.byref(depth)):
    raise SystemExit("XGetGeometry failed")
if not (0 < width.value <= 1600 and 0 < height.value <= 1000 and depth.value == 24):
    raise SystemExit("unexpected window geometry or depth")
image = x.XGetImage(display, window, 0, 0, width.value, height.value, ctypes.c_ulong(-1).value, 2)
if not image:
    raise SystemExit("XGetImage failed")
raw = bytearray()
for y in range(height.value):
    raw.append(0)
    for column in range(width.value):
        pixel = x.XGetPixel(image, column, y)
        raw.extend(((pixel >> 16) & 255, (pixel >> 8) & 255, pixel & 255))
x.XDestroyImage(image)
x.XCloseDisplay(display)

def chunk(kind, data):
    return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width.value, height.value, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")
with open(sys.argv[2], "xb") as output:
    output.write(png)
