# OpenTDX-PITE

面向唐都 TDX-PITE / TD-PITE 8086 实验箱（CH340 USB 串口，`115200 8N1`，DTR/RTS）的开源上位机调试工具（`opentdx-pite.exe`）。单文件集成交互式 TUI 调试器、命令行 CLI、16×16 虚拟点阵屏以及 PC 键盘 / MIDI 实时演奏台，不依赖原厂 `TDX-PITE.exe`。

- 串口协议、FPGA/CPLD 解锁序列、内存映射与扩展帧协议见 [PROTOCOL.md](PROTOCOL.md)
- 配套 PC 键盘 / MIDI 8086 接收端示例见 [examples/SYNTH.ASM](examples/SYNTH.ASM)

## 核心特性

- **冷复位全自动解锁**：联机握手自动执行 FPGA `*P#` 解锁、监控标志 `0000:04FF = 0x11` 初始化，以及 `0740H..074AH` CPLD I/O 总线解锁（无需先打开原厂软件即可直接驱动 `IOY0..IOY3` 外设）。
- **交互式 TUI 调试器（默认模式）**：基于 Bubbletea + Lipgloss，支持鼠标点击与滚轮；一屏显示 14 个 8086 寄存器（带变更高亮）、FLAGS 标志位、栈顶 8 个字以及 5 个功能页签。
- **可靠的 `.exe` / `.bin` 装载**：自动解析 DOS 16 位 MZ 重定位表并设置 `0000:047C` 入口，通过 `\r2\r` 二进制分块写入并逐块读回校验，避开原厂 HEX 下载卡死在 `WAITTING...` 的问题。
- **16×16 虚拟点阵（`4 点阵` 页）**：拦截串口 `~M<64 hex>\r\n` 帧报文并在终端实时渲染 16×16 红点阵（自动切页、显示帧率，不刷屏控制台）。
- **PC 键盘钢琴与零编译 MIDI 直播（`5 弹奏` 页）**：内置 3 套键盘布局（DAW 双八度 / 简谱 3×7 三八度 / VirtualPiano 36 白键），支持 `C2..B6` 五个八度、FC 颤音/琶音音效切换，并支持直接选/拖入任意 `.mid` 文件实时串流给实验箱 8254 发声。
- **完整非交互 CLI**：覆盖串口枚举、联机探测、寄存器读写、单步、连续运行、断点运行、装载校验、内存读写、反汇编与软复位。

## 编译构建

```sh
go test -race ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o opentdx-pite.exe .
```

## 使用方法

运行前先关闭原厂 `TDX-PITE.exe`、`Wmd86.exe` 等占用串口的程序。`-port` 默认为 `auto`，优先挑选 USB 转串口设备。

### 交互式 TUI

```powershell
.\opentdx-pite.exe
.\opentdx-pite.exe -port COM8
```

右侧 5 个页签（按 `1` ~ `5` 或鼠标点击切换）：

- `1 代码`：当前 `CS:IP` 处的 8086 反汇编（`>` 当前指令，`*` 断点）。
- `2 内存`：16 字节/行 Hex + ASCII，`Up`/`Down`/`PgUp`/`PgDn` 或滚轮翻页。
- `3 控制台`：实时接收 `INT 21h / AH=02h` 串口输出；运行时按 `Enter`/`I` 进入输入模式，`Esc` 退出。
- `4 点阵`：实时渲染下位机推送的 `~M<64 hex>\r\n` 16×16 虚拟点阵。
- `5 弹奏`：配套 [examples/SYNTH.ASM](examples/SYNTH.ASM)（或兼容协议固件）使用；`\` 切换 3 套钢琴键盘布局，`[`/`]` 升降八度，`-`/`=` 切换 FC 音效，`Tab` 切换自动松手/延音，`Space` 消音，`/` 或拖入 `.mid` 文件零编译直播，`Esc` 退出演奏并通知实验箱返回菜单。

常用快捷键：

| 按键 | 功能 |
| --- | --- |
| `S` | 单步执行并刷新寄存器、代码、栈和内存 |
| `R` | 连续运行并实时轮询串口控制台 / 虚拟点阵 |
| `X` | 发送 Ctrl-C 停止运行并同步现场 |
| `B` | 运行到断点（`SSSS:OOOO`） |
| `L` | 装载 `.exe` / `.bin`（支持 Tab 补全与文件拖入） |
| `G` / `E` | 内存跳转 / 在线改字节 |
| `M` / `0` | 手动刷新现场 / 软复位监控程序 |
| `1` ~ `5` | 切换 代码 / 内存 / 控制台 / 点阵 / 弹奏 页签 |
| `Q` | 退出 TUI（运行态按 `Ctrl+C` 仅停止 CPU） |

### 命令行 CLI

```powershell
# 串口扫描、联机探测、读寄存器
.\opentdx-pite.exe -command ports
.\opentdx-pite.exe -command probe
.\opentdx-pite.exe -command regs

# 单步、连续运行、断点与停止
.\opentdx-pite.exe -command step -count 5
.\opentdx-pite.exe -command run -duration-seconds 30
.\opentdx-pite.exe -command bp -addr 0800:0012
.\opentdx-pite.exe -command stop

# 装载 .exe 或 .bin（默认基址 0800:0000，默认读回校验）
.\opentdx-pite.exe -command load -file .\examples\SYNTH.EXE -run=true

# 内存读写、反汇编与软复位
.\opentdx-pite.exe -command read-mem -addr 0800:0000 -len 128
.\opentdx-pite.exe -command write-mem -addr 0800:0100 -data "B8 34 12"
.\opentdx-pite.exe -command disasm -addr 0800:0000 -count 16
.\opentdx-pite.exe -command reset
```

## 免责声明与许可证

- 本项目为独立开源实现，与西安唐都科教仪器公司无任何官方关联，仓库中不包含任何原厂二进制、固件或受版权保护的资源。
- 本项目采用 [MITNC-1.0](../LICENSE)（MIT + NO CLAUDE License）。
