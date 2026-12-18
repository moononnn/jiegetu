// 视频录制用的指针追踪：每十几毫秒往 stdout 打一行
//   「x y 左 右 中 可见 滚轮纵向累计 滚轮横向累计 键序号 按住键」
//
// 不挂任何全局低级钩子（以前的 WH_MOUSE_LL / WH_KEYBOARD_LL 已撤）：钩子插在系统输入链最
// 前面，这个进程的线程稍慢就会把全系统的鼠标键盘一起拖住（实测录制开头能卡住滚轮、黑屏数秒）。
// 现在：
//   - 滚轮：RAW INPUT（RIDEV_INPUTSINK）只发给本进程自己的隐藏消息窗，不拦也不改别的事件的投递；
//   - 按键：每拍用 GetAsyncKeyState 轮询当前按住的 VK 码，和位置、三个鼠标键一套读法；
//   - 累计值单调递增，读侧两次取差就是这期间的滚动量，丢行/跳帧都不影响结果。
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;
using System.Threading;

static class CursorTracker {
    [StructLayout(LayoutKind.Sequential)] struct POINT { public int X, Y; }
    [StructLayout(LayoutKind.Sequential)] struct CURSORINFO { public int cbSize; public int flags; public IntPtr hCursor; public POINT pt; }
    [StructLayout(LayoutKind.Sequential)] struct MSG { public IntPtr hwnd; public uint message; public IntPtr wParam; public IntPtr lParam; public uint time; public POINT pt; }

    [DllImport("user32.dll")] static extern bool GetCursorInfo(ref CURSORINFO info);
    // Windows 默认定时器精度是 15.6ms：Thread.Sleep(8) 实际睡 16ms，采样率被硬卡在每秒 64 个点，
    // 一条 560ms 的轨迹尾巴只有 38 个点，快甩时两帧之间隔七十多像素，画出来就是折线。
    // 录制期间申请 1ms 精度，进程退出时系统自己回收。
    [DllImport("winmm.dll", EntryPoint = "timeBeginPeriod")] static extern uint TimeBeginPeriod(uint period);
    [DllImport("user32.dll")] static extern bool GetCursorPos(out POINT point);
    [DllImport("user32.dll")] static extern short GetAsyncKeyState(int key);
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    [DllImport("kernel32.dll")] static extern IntPtr GetModuleHandleW(string name);

    // 滚轮：RAW INPUT 发到本进程自己的隐藏消息窗。不用钩子，不插进别人的事件链。
    static class Wheel {
        [StructLayout(LayoutKind.Sequential)] struct WNDCLASS {
            public uint style; public WndProc lpfnWndProc;
            public int cbClsExtra, cbWndExtra;
            public IntPtr hInstance, hIcon, hCursor, hbrBackground;
            public string lpszMenuName, lpszClassName;
        }
        [StructLayout(LayoutKind.Sequential)] struct RAWINPUTDEVICE {
            public ushort usUsagePage, usUsage; public uint dwFlags; public IntPtr hwndTarget;
        }
        [StructLayout(LayoutKind.Sequential)] struct RAWINPUTHEADER {
            public uint dwType, dwSize; public IntPtr hDevice, wParam;
        }
        [StructLayout(LayoutKind.Sequential)] struct RAWMOUSE {
            public ushort usFlags;
            public ushort pad; // ulButtons 联合体按 4 字节对齐，usFlags 后要补 2 字节
            public ushort usButtonFlags; public short usButtonData;
            public uint ulRawButtons; public int lLastX, lLastY; public uint ulExtraInformation;
        }

        const uint WM_INPUT = 0x00FF;
        const uint RID_INPUT = 0x10000003;
        const ushort RI_MOUSE_WHEEL = 0x0400, RI_MOUSE_HWHEEL = 0x0800;
        const uint RIDEV_INPUTSINK = 0x00000100;

        delegate IntPtr WndProc(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);

        [DllImport("user32.dll")] static extern ushort RegisterClassW(ref WNDCLASS wc);
        [DllImport("user32.dll")] static extern IntPtr CreateWindowExW(uint exStyle, string className, string title, uint style,
            int x, int y, int width, int height, IntPtr parent, IntPtr menu, IntPtr instance, IntPtr param);
        [DllImport("user32.dll")] static extern IntPtr DefWindowProcW(IntPtr hwnd, uint msg, IntPtr wParam, IntPtr lParam);
        [DllImport("user32.dll")] static extern bool RegisterRawInputDevices(RAWINPUTDEVICE[] devices, uint count, uint size);
        [DllImport("user32.dll")] static extern uint GetRawInputData(IntPtr hRawInput, uint command, IntPtr data, ref uint size, uint headerSize);
        [DllImport("user32.dll")] static extern int GetMessageW(out MSG msg, IntPtr hwnd, uint min, uint max);
        [DllImport("user32.dll")] static extern bool TranslateMessage(ref MSG msg);
        [DllImport("user32.dll")] static extern IntPtr DispatchMessageW(ref MSG msg);

        static long vertical, horizontal;
        static WndProc proc; // 必须留引用，否则委托被回收后窗口过程会崩

        public static long Vertical { get { return Interlocked.Read(ref vertical); } }
        public static long Horizontal { get { return Interlocked.Read(ref horizontal); } }

        static void ReadWheel(IntPtr hRawInput) {
            uint headerSize = (uint)Marshal.SizeOf(typeof(RAWINPUTHEADER));
            uint size = 0;
            GetRawInputData(hRawInput, RID_INPUT, IntPtr.Zero, ref size, headerSize);
            if (size <= headerSize || size > 4096) return;
            IntPtr buffer = Marshal.AllocHGlobal((int)size);
            try {
                if (GetRawInputData(hRawInput, RID_INPUT, buffer, ref size, headerSize) != size) return;
                var header = (RAWINPUTHEADER)Marshal.PtrToStructure(buffer, typeof(RAWINPUTHEADER));
                if (header.dwType != 0) return; // 0 = RIM_TYPEMOUSE
                var mouse = (RAWMOUSE)Marshal.PtrToStructure(IntPtr.Add(buffer, (int)headerSize), typeof(RAWMOUSE));
                if (Environment.GetEnvironmentVariable("JIEGETU_TRACKER_DEBUG") == "1") Console.Error.WriteLine("raw input flags=" + mouse.usButtonFlags + " data=" + mouse.usButtonData);
                if (mouse.usButtonData == 0) return;
                // usButtonData 是有符号滚动量：向上/向右为正，一格 120。
                if ((mouse.usButtonFlags & RI_MOUSE_WHEEL) != 0) Interlocked.Add(ref vertical, mouse.usButtonData);
                else if ((mouse.usButtonFlags & RI_MOUSE_HWHEEL) != 0) Interlocked.Add(ref horizontal, mouse.usButtonData);
            } finally { Marshal.FreeHGlobal(buffer); }
        }

        static IntPtr OnMessage(IntPtr hwnd, uint msg, IntPtr wParam, IntPtr lParam) {
            if (msg == WM_INPUT) ReadWheel(lParam);
            return DefWindowProcW(hwnd, msg, wParam, lParam);
        }

        // 注册失败就退化成没有滚轮信息，其它采样照旧；不碰任何别的窗口。
        public static void Start() {
            var thread = new Thread(() => {
                proc = OnMessage;
                var wc = new WNDCLASS();
                wc.lpfnWndProc = proc;
                wc.hInstance = GetModuleHandleW(null);
                wc.lpszClassName = "JiegetuCursorRawWheel";
                if (RegisterClassW(ref wc) == 0) { Console.Error.WriteLine("raw: RegisterClass failed " + Marshal.GetLastWin32Error()); return; }
                IntPtr hwnd = CreateWindowExW(0, wc.lpszClassName, "jiegetu-cursor-raw", 0, 0, 0, 0, 0,
                    IntPtr.Zero, IntPtr.Zero, wc.hInstance, IntPtr.Zero);
                if (hwnd == IntPtr.Zero) { Console.Error.WriteLine("raw: CreateWindow failed " + Marshal.GetLastWin32Error()); return; }
                var devices = new RAWINPUTDEVICE[1];
                devices[0].usUsagePage = 0x01; // generic desktop
                devices[0].usUsage = 0x02;     // mouse
                devices[0].dwFlags = RIDEV_INPUTSINK;
                devices[0].hwndTarget = hwnd;
                if (!RegisterRawInputDevices(devices, 1, (uint)Marshal.SizeOf(typeof(RAWINPUTDEVICE)))) { Console.Error.WriteLine("raw: RegisterRawInputDevices failed " + Marshal.GetLastWin32Error()); return; }
                MSG msg;
                while (GetMessageW(out msg, IntPtr.Zero, 0, 0) > 0) {
                    TranslateMessage(ref msg);
                    DispatchMessageW(ref msg);
                }
            });
            thread.IsBackground = true;
            thread.Start();
        }
    }

    // 键盘：每拍轮询当前按住的键（跳过 1..7 的鼠标键/取消键），变了就更新列表、序号加一。
    static class Keys {
        static readonly object gate = new object();
        static readonly List<int> held = new List<int>();
        static readonly List<int> now = new List<int>();
        static long seq;

        public static void Poll() {
            now.Clear();
            for (int vk = 8; vk < 255; vk++) {
                if ((GetAsyncKeyState(vk) & 0x8000) != 0) now.Add(vk);
            }
            lock (gate) {
                bool changed = now.Count != held.Count;
                if (!changed) {
                    for (int i = 0; i < now.Count; i++) {
                        if (now[i] != held[i]) { changed = true; break; }
                    }
                }
                if (!changed) return;
                if (Environment.GetEnvironmentVariable("JIEGETU_TRACKER_DEBUG") == "1") Console.Error.WriteLine("keys changed -> " + string.Join(",", now.ConvertAll(x => x.ToString()).ToArray()));
                held.Clear();
                held.AddRange(now);
                seq++;
            }
        }

        // 序号和列表一起取，保证读到的两样对得上。返回逗号分隔的 VK，空集合给 -。
        public static string Snapshot(out long serial) {
            lock (gate) {
                serial = seq;
                if (held.Count == 0) return "-";
                var parts = new string[held.Count];
                for (int i = 0; i < held.Count; i++) parts[i] = held[i].ToString(System.Globalization.CultureInfo.InvariantCulture);
                return string.Join(",", parts);
            }
        }
    }

    static void Main(string[] args) {
        SetThreadDpiAwarenessContext(new IntPtr(-4));
        // 不再调 TimeBeginPeriod(1)：那是全系统级别的定时器精度抬升，开销和副作用不只在本进程。
        int interval = 15;
        if (args.Length > 0) int.TryParse(args[0], out interval);
        if (interval < 5) interval = 5;
        if (interval > 200) interval = 200;
        Wheel.Start();
        var output = Console.Out;
        // 定时靠绝对时刻排：Thread.Sleep 本身不准，每个误差都累到下一条上，三秒就跑成 12ms 一行。
        // 每条都按「应该在什么时候轮到」睡，误差不累积。
        var watch = System.Diagnostics.Stopwatch.StartNew();
        long nextAt = 0;
        while (true) {
            var info = new CURSORINFO { cbSize = Marshal.SizeOf(typeof(CURSORINFO)) };
            if (!GetCursorInfo(ref info)) break;
            int showing = (info.flags & 1) != 0 ? 1 : 0;
            // 位置单独向 GetCursorPos 要。输入框、编辑器这些地方会换成自绘的 I 形光标，
            // 系统光标被藏起来，CURSORINFO.pt 就停在隐藏前的旧位置，轨迹会错位。
            // GetCursorPos 不管藏着还是显着，给的都是真实位置。
            POINT pt;
            if (!GetCursorPos(out pt)) pt = info.pt;
            int left = (GetAsyncKeyState(0x01) & 0x8000) != 0 ? 1 : 0;
            int right = (GetAsyncKeyState(0x02) & 0x8000) != 0 ? 1 : 0;
            int middle = (GetAsyncKeyState(0x04) & 0x8000) != 0 ? 1 : 0;
            Keys.Poll();
            long keySeq;
            string keyHeld = Keys.Snapshot(out keySeq);
            output.WriteLine(pt.X + " " + pt.Y + " " + left + " " + right + " " + middle + " " + showing
                + " " + Wheel.Vertical + " " + Wheel.Horizontal + " " + keySeq + " " + keyHeld);
            output.Flush();
            nextAt += interval;
            int wait = (int)(nextAt - watch.ElapsedMilliseconds);
            if (wait > 0) Thread.Sleep(wait);
            else nextAt = watch.ElapsedMilliseconds;
        }
    }
}
