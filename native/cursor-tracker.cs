// 视频录制用的指针追踪：每十几毫秒往 stdout 打一行
//   「x y 左 右 中 可见 滚轮纵向累计 滚轮横向累计 键序号 按住键」
// 位置与三个鼠标键读系统状态；滚轮没有“按住”状态，只能从事件拿，所以在独立线程挂一个
// 低级鼠标钩子（WH_MOUSE_LL）：回调里只做一次加法，不拦截、不改事件、不带时间戳或内容。
// 累计值单调递增，读侧两次取差就是这期间的滚动量，丢行/跳帧都不影响结果。
// 键盘同理挂一个低级钩子（WH_KEYBOARD_LL），只维护“当前按住的 VK 码列表”和一个变化序号，
// 不记录按键历史、不做日志、不拦、不改，松手就从列表里去掉。
using System;
using System.Runtime.InteropServices;
using System.Threading;

static class CursorTracker {
    [StructLayout(LayoutKind.Sequential)] struct POINT { public int X, Y; }
    [StructLayout(LayoutKind.Sequential)] struct CURSORINFO { public int cbSize; public int flags; public IntPtr hCursor; public POINT pt; }
    [StructLayout(LayoutKind.Sequential)] struct MSLLHOOKSTRUCT { public POINT pt; public uint mouseData; public uint flags; public uint time; public IntPtr dwExtraInfo; }
    [StructLayout(LayoutKind.Sequential)] struct MSG { public IntPtr hwnd; public uint message; public IntPtr wParam; public IntPtr lParam; public uint time; public POINT pt; }

    static class Wheel {
        const int WH_MOUSE_LL = 14;
        const int WM_MOUSEWHEEL = 0x020A;
        const int WM_MOUSEHWHEEL = 0x020E;

        [DllImport("user32.dll")] static extern IntPtr SetWindowsHookExW(int idHook, LowLevelMouseProc callback, IntPtr module, uint threadId);
        [DllImport("user32.dll")] static extern bool UnhookWindowsHookEx(IntPtr hook);
        [DllImport("user32.dll")] static extern IntPtr CallNextHookEx(IntPtr hook, int code, IntPtr wParam, IntPtr lParam);
        [DllImport("kernel32.dll")] static extern IntPtr GetModuleHandleW(string name);
        [DllImport("user32.dll")] static extern int GetMessageW(out MSG msg, IntPtr hwnd, uint min, uint max);
        [DllImport("user32.dll")] static extern IntPtr TranslateMessage(ref MSG msg);
        [DllImport("user32.dll")] static extern IntPtr DispatchMessageW(ref MSG msg);

        delegate IntPtr LowLevelMouseProc(int code, IntPtr wParam, IntPtr lParam);

        // 累计滚动量（一格 WHEEL_DELTA=120，向上/向右为正）。只用 Interlocked，不读别的。
        static long vertical, horizontal;
        static LowLevelMouseProc callback;      // 必须留引用，否则委托被回收后钩子回调会崩

        public static long Vertical { get { return Interlocked.Read(ref vertical); } }
        public static long Horizontal { get { return Interlocked.Read(ref horizontal); } }

        static IntPtr OnMouse(int code, IntPtr wParam, IntPtr lParam) {
            if (code >= 0) {
                int message = wParam.ToInt32();
                if (message == WM_MOUSEWHEEL || message == WM_MOUSEHWHEEL) {
                    var data = (MSLLHOOKSTRUCT)Marshal.PtrToStructure(lParam, typeof(MSLLHOOKSTRUCT));
                    // mouseData 的高 16 位是有符号滚动量；向下/向左为负。
                    int delta = (short)((data.mouseData >> 16) & 0xFFFF);
                    if (delta != 0) {
                        if (message == WM_MOUSEWHEEL) Interlocked.Add(ref vertical, delta);
                        else Interlocked.Add(ref horizontal, delta);
                    }
                }
            }
            // 原样往下传：只看，不吞。
            return CallNextHookEx(IntPtr.Zero, code, wParam, lParam);
        }

        // 低级钩子要一个会跑消息循环的线程才会回调；挂不上就退化成没有滚轮信息。
        public static void Start() {
            var thread = new Thread(() => {
                callback = OnMouse;
                var hook = SetWindowsHookExW(WH_MOUSE_LL, callback, GetModuleHandleW(null), 0);
                if (hook == IntPtr.Zero) return;
                MSG msg;
                while (GetMessageW(out msg, IntPtr.Zero, 0, 0) > 0) {
                    TranslateMessage(ref msg);
                    DispatchMessageW(ref msg);
                }
                UnhookWindowsHookEx(hook);
            });
            thread.IsBackground = true;
            thread.Start();
        }
    }

    [DllImport("user32.dll")] static extern bool GetCursorInfo(ref CURSORINFO info);
    // Windows 默认定时器精度是 15.6ms：Thread.Sleep(8) 实际睡 16ms，采样率被硬卡在每秒 64 个点，
    // 一条 560ms 的轨迹尾巴只有 38 个点，快甩时两帧之间隔七十多像素，画出来就是折线。
    // 录制期间申请 1ms 精度，进程退出时系统自己回收。
    [DllImport("winmm.dll", EntryPoint = "timeBeginPeriod")] static extern uint TimeBeginPeriod(uint period);
    [DllImport("user32.dll")] static extern bool GetCursorPos(out POINT point);
    [DllImport("user32.dll")] static extern short GetAsyncKeyState(int key);
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);

    // 键盘：跟滚轮钩子同一套写法，只多维护一个「当前按住的键」。
    // 重复只为了两个 helper 各自独立编译，不引第三份源码。
    static class Keys {
        const int WH_KEYBOARD_LL = 13;
        const int WM_KEYDOWN = 0x0100, WM_KEYUP = 0x0101, WM_SYSKEYDOWN = 0x0104, WM_SYSKEYUP = 0x0105;

        [StructLayout(LayoutKind.Sequential)] struct KBDLLHOOKSTRUCT { public uint vkCode, scanCode, flags, time; public IntPtr dwExtraInfo; }
        [StructLayout(LayoutKind.Sequential)] struct KEYMSG { public IntPtr hwnd; public uint message; public IntPtr wParam, lParam; public uint time; public int x, y; }

        [DllImport("user32.dll")] static extern IntPtr SetWindowsHookExW(int idHook, LowLevelKeyboardProc callback, IntPtr module, uint threadId);
        [DllImport("user32.dll")] static extern bool UnhookWindowsHookEx(IntPtr hook);
        [DllImport("user32.dll")] static extern IntPtr CallNextHookEx(IntPtr hook, int code, IntPtr wParam, IntPtr lParam);
        [DllImport("kernel32.dll")] static extern IntPtr GetModuleHandleW(string name);
        [DllImport("user32.dll")] static extern int GetMessageW(out KEYMSG msg, IntPtr hwnd, uint min, uint max);
        [DllImport("user32.dll")] static extern IntPtr TranslateMessage(ref KEYMSG msg);
        [DllImport("user32.dll")] static extern IntPtr DispatchMessageW(ref KEYMSG msg);

        delegate IntPtr LowLevelKeyboardProc(int code, IntPtr wParam, IntPtr lParam);

        static LowLevelKeyboardProc callback;      // 同样必须留引用，否则钩子回调会崩
        static readonly object gate = new object();
        static readonly System.Collections.Generic.List<int> held = new System.Collections.Generic.List<int>();
        static long seq;                            // 集合每变一次加一，读侧靠它判断“换了一组键”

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

        static IntPtr OnKey(int code, IntPtr wParam, IntPtr lParam) {
            if (code >= 0) {
                int message = wParam.ToInt32();
                bool down = message == WM_KEYDOWN || message == WM_SYSKEYDOWN;
                bool up = message == WM_KEYUP || message == WM_SYSKEYUP;
                if (down || up) {
                    var data = (KBDLLHOOKSTRUCT)Marshal.PtrToStructure(lParam, typeof(KBDLLHOOKSTRUCT));
                    int vk = (int)data.vkCode;
                    lock (gate) {
                        int index = held.IndexOf(vk);
                        if (down) { if (index < 0) { held.Add(vk); seq++; } }
                        else if (index >= 0) { held.RemoveAt(index); seq++; }
                    }
                }
            }
            // 原样往下传：只看，不吞。
            return CallNextHookEx(IntPtr.Zero, code, wParam, lParam);
        }

        // 同样要有消息循环才回调；挂不上就退化成没有按键标签，其余效果照旧。
        public static void Start() {
            var thread = new Thread(() => {
                callback = OnKey;
                var hook = SetWindowsHookExW(WH_KEYBOARD_LL, callback, GetModuleHandleW(null), 0);
                if (hook == IntPtr.Zero) return;
                KEYMSG msg;
                while (GetMessageW(out msg, IntPtr.Zero, 0, 0) > 0) {
                    TranslateMessage(ref msg);
                    DispatchMessageW(ref msg);
                }
                UnhookWindowsHookEx(hook);
            });
            thread.IsBackground = true;
            thread.Start();
        }
    }

    static void Main(string[] args) {
        SetThreadDpiAwarenessContext(new IntPtr(-4));
        TimeBeginPeriod(1);
        int interval = 15;
        if (args.Length > 0) int.TryParse(args[0], out interval);
        if (interval < 5) interval = 5;
        if (interval > 200) interval = 200;
        Wheel.Start();
        Keys.Start();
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
