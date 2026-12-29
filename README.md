# OpenTDX-PITE

面向唐都 TDX-PITE / TD-PITE 8086 实验箱（CH340 USB 串口，`115200 8N1`，DTR/RTS）的开源上位机调试工具（`opentdxpite.exe`）。单个可执行文件集成了交互式 TUI 调试器和命令行 CLI，可直接装载 `.exe`（MZ 重定位）和 `.bin` 文件，不依赖原厂 `TDX-PITE.exe`。

串口协议、FPGA 解锁序列与内存映射说明见 [PROTOCOL.md](PROTOCOL.md)。

## 功能特性

- **纯 Go 单文件**：直接调用 Win32 串口接口，自动扫描系统串口并优先选择 USB 转串口设备（避开主板自带 COM1）。
- **交互式 TUI 调试器（默认模式）**：基于 Bubbletea + Lipgloss，支持鼠标点击工具栏、切换页签和滚轮翻页；一屏显示 14 个 8086 寄存器（带变更差异高亮）、FLAGS 位解析、实时栈顶 8 个字、代码反汇编、Hex+ASCII 内存视图和串口控制台。
- **可靠的 `.exe` / `.bin` 装载**：解析 MZ 重定位表并换算入口 CS:IP，通过监控 `\r2\r` 分块写入并逐块读回校验，避开原厂 HEX 下载模式失败后卡在 `WAITTING...` 的问题。
- **串口控制台**：连续运行时实时接收用户程序 `INT 21h / AH=02h` 输出，并支持向运行中的程序发送输入行。
- **完整命令行 CLI**：覆盖串口枚举、联机探测、寄存器读取、单步、连续运行、断点运行、装载校验、内存读写、反汇编与软复位。

## 编译构建

在 Windows 或交叉编译环境下执行（Go 1.24+）：

```sh
go test .
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o opentdxpite.exe .
```

## 使用方法

运行前先关闭原厂 `TDX-PITE.exe`、`Wmd86.exe` 等占用串口的程序。`-port` 默认为 `auto`，会自动优先挑选 USB 串口。

### 交互式 TUI

```powershell
.\opentdxpite.exe
.\opentdxpite.exe -port COM8
```

界面布局：

- 顶栏：程序名、COM 端口、状态徽标（`HALTED` / `RUNNING` / `DISCONNECTED`）、已装载文件路径，运行时显示计时秒表。
- 左侧：14 个寄存器（`AX BX CX DX SP BP SI DI CS IP DS ES SS FL`，相对上次刷新的变化值高亮）、FLAGS 位名、当前 `SS:SP` 处 8 个栈字。
- 右侧 3 个页签（按 `1` / `2` / `3` 或鼠标点击切换）：
  - `1 代码`：从当前 `CS:IP` 开始的 8086 反汇编，`>` 标记当前指令，`*` 标记运行断点。
  - `2 内存`：每行 16 字节 Hex + ASCII，`Up`/`Down`/`PgUp`/`PgDn` 或滚轮翻页。
  - `3 控制台`：实时串口输出；运行时按 `Enter` 或 `I` 进入输入模式，输入后按 `Enter` 整行发送（末尾自动附 `\r`），按 `Esc` 退出输入模式。

快捷键：

| 按键 | 功能 |
| --- | --- |
| `S` | 单步执行一条指令并刷新寄存器、代码、栈和内存 |
| `R` | 连续运行（每约 80ms 轮询串口控制台输出） |
| `X` | 停止运行（发送 Ctrl-C 中断）并刷新寄存器、代码、内存和栈 |
| `B` | 运行到断点，底部输入 `SSSS:OOOO` 后回车（支持带 `0x` 前缀或省略段地址） |
| `L` | 装载 `.exe` / `.bin`，行内提示符支持 Tab / Shift+Tab 补全、Up/Down 选候选、Right 补全目录，也可直接把文件拖进终端 |
| `G` | 跳转内存视图地址（`SSSS:OOOO`）并切到内存页 |
| `E` | 在线改字节（`SSSS:OOOO XX`，只写一个值如 `B8` 则写入当前内存视图起始地址） |
| `M` | 手动刷新寄存器、代码、内存和栈（需在停止态） |
| `0` | 软复位监控程序（`Reset`），并清空本地控制台缓存 |
| `1` / `2` / `3` | 切换右侧代码 / 内存 / 控制台页签 |
| `Q` | 退出 TUI（`Ctrl+C` 在运行态触发停止，在停止态退出） |

### 命令行 CLI

通过 `-command` 指定子命令（不带 `-command` 时默认进入 TUI）：

```powershell
# 串口扫描、联机探测、读寄存器
.\opentdxpite.exe -command ports
.\opentdxpite.exe -command probe
.\opentdxpite.exe -command regs

# 单步 N 次并打印寄存器与下一条指令（默认 -count 1）
.\opentdxpite.exe -command step -count 5

# 连续运行并实时打印串口输出，到时自动停止；默认最长 10 秒
# -duration-seconds 0 表示不限时（靠 Ctrl-C 结束）；加 -console 可将本机键盘输入转发给下位机
.\opentdxpite.exe -command run -duration-seconds 30
.\opentdxpite.exe -command run -duration-seconds 0 -console

# 中断当前运行 / 运行到断点（检测到监控提示符或超时/Ctrl-C 后打印寄存器）
.\opentdxpite.exe -command stop
.\opentdxpite.exe -command bp -addr 0200:0012

# 装载 .exe 或 .bin（-seg 为十六进制装载段，默认 0800；-verify 默认 true；-run 装载后立即运行）
.\opentdxpite.exe -command load -file .\hello.exe
.\opentdxpite.exe -command load -file .\prog.bin -seg 0800 -verify=true -run=true

# 内存读写与反汇编（地址均为十六进制 SSSS:OOOO，-addr 省略时默认 0800:0000）
.\opentdxpite.exe -command read-mem -addr 0800:0000 -len 128
.\opentdxpite.exe -command write-mem -addr 0800:0100 -data "B8 34 12"
.\opentdxpite.exe -command disasm -addr 0800:0000 -count 16

# 软复位监控程序
.\opentdxpite.exe -command reset
```

注意：`run` / `bp` / `load -run` 结束时会自动发送 Ctrl-C 停止 CPU 并读回寄存器；程序若在 8086 上正常返回监控器，也可提前按 Ctrl-C 结束等待。

## 装载地址说明

- `.bin` 从 `-seg:0000` 开始写入（默认 `0800:0000`，线性地址 `0x08000`，避开中断向量表、监控工作区及 `0000:7FFC` 监控栈）。
- `.exe` 按 MZ 文件头计算装载段与重定位项，入口设为 `EntryCS:EntryIP`；装载完成后通过写入 `0000:047C` 入口槽设置监控器下次 `G` / `T` / `B` 的起点。

## 免责声明与许可证

- 本项目为独立开源实现，与西安唐都科教仪器公司无任何官方关联，仓库中不包含任何原厂二进制、固件或受版权保护的资源。
- 本项目采用 [MITNC-1.0](LICENSE)（MIT + NO CLAUDE License）。
