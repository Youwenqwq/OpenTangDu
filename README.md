# OpenTangDu

面向西安唐都科教仪器（TangDu）微机与计组实验箱的开源上位机套件。所有工具均为纯 Go（`CGO_ENABLED=0`）单文件可执行程序，零运行时依赖，提供交互式 TUI 调试器与完整命令行 CLI。

## 支持设备

| 目录 | 目标实验箱 | 产物 | 主要能力 | 文档 |
| --- | --- | --- | --- | --- |
| [`opencma/`](opencma/) | TD-CMA 复杂模型机（`57600 8E1`） | `opencma.exe` | 交互式 TUI 调试器、单拍/单周期/单指令步进、内置 C 子集编译器与源码级真机调试、离线仿真 | [README](opencma/README.md) · [协议](opencma/PROTOCOL.md) |
| [`opentdx-pite/`](opentdx-pite/) | TDX-PITE / TD-PITE 8086（`115200 8N1`） | `opentdx-pite.exe` | FPGA + CPLD 冷复位总线解锁、8086 反汇编、MZ `.exe` 重定位装载校验、16×16 虚拟点阵、3 布局 PC 钢琴与 MIDI 实时串流 | [README](opentdx-pite/README.md) · [协议](opentdx-pite/PROTOCOL.md) |

## 快速构建

需要 Go 1.24+：

```sh
# 测试全部模块
(cd opencma && go test -race ./...)
(cd opentdx-pite && go test -race ./...)

# 交叉编译 Windows amd64 单文件
(cd opencma && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../opencma.exe .)
(cd opentdx-pite && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../opentdx-pite.exe .)
```

也可以直接从 GitHub Releases 下载预编译的 `opencma.exe` 与 `opentdx-pite.exe`。

## 免责声明与许可证

- 本项目为独立开源实现，与西安唐都科教仪器公司无任何官方关联，仓库中不包含任何原厂二进制、固件或受版权保护的资源。
- 本项目采用 [MITNC-1.0](LICENSE)（MIT + NO CLAUDE License）。
