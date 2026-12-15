# 数据 ISO 打包与虚拟光驱

适用于把脚本和离线文件通过 ESXi datastore 分发给虚拟机。数据 ISO 在客户机内只读，挂载后可以浏览和复制，执行脚本是独立操作。若控制台长文本输入不稳定，可以通过 ISO 分发，只用控制台发送简短的检查或执行命令。

## 打包与上传

1. 确认待打包的源目录、ISO 输出路径和卷标。检查源目录的文件清单，把 ISO 输出到源目录之外。
2. 用支持 ISO 9660 和 Joliet 的工具构建数据 ISO。将 macOS 示例中的路径和卷标替换为本次使用的值。

   ```sh
   set -eu
   source_dir='/path/to/source'
   output_iso='/path/to/output/media.iso'
   volume_label='DATA_MEDIA'
   test -d "$source_dir"
   test ! -e "$output_iso"
   hdiutil makehybrid -iso -joliet -default-volume-name "$volume_label" \
     -o "$output_iso" "$source_dir"
   bsdtar -tf "$output_iso"
   shasum -a 256 "$output_iso"
   ```

3. 确认 Profile、目标 datastore、完整路径和是否有同名文件。上传后读回文件名和大小，条件允许时回下载比对 SHA-256。先用当前 CLI `--help` 和 MCP 工具清单确认入口。这两者若缺少本地上传或光驱编辑能力，可用已授权的 ESXi Host Client（存储浏览器上传、虚拟机编辑设置挂载）或 VMware API。`datastore copy` 用于已有 datastore 文件，`vm edit` 只使用当前版本支持的字段。遇到权限拒绝按原入口处理。

## 在线挂载与验收

1. 核对唯一 VM、光驱、原介质和连接状态，确认 datastore 对运行该 VM 的主机可达。已有空闲光驱时优先复用。记录原 backing、当前连接、开机连接和客户机控制设置，供恢复。已有介质正在使用、设备被锁定或热修改不受支持时，先停止本次光驱变更并读回状态。
2. 在 **编辑设置 → CD/DVD 驱动器** 选择 **数据存储 ISO 文件**，指定 `[datastore] path/name.iso` 并勾选 **已连接**。在线临时使用时按原值保留开机连接选项，用户明确要求重启后自动挂载时才调整 **启动时连接**。已开机且支持热修改的 VM 无需重启。批量分发先验收一台，再分批连接。
3. ESXi 侧回读 ISO 路径和连接状态。Windows 侧在 **此电脑** 按 DVD 卷标打开并核对文件清单。盘符以客户机实测为准，可以用 `Get-Volume -FileSystemLabel '<实际卷标>'` 查找。仅授权挂载或浏览时，到文件可见为止。

## 常连、换版与卸载

- 当前在线保持连接和启动时自动连接是两个设置。持久挂载时，确认后续启动或迁移所涉及的主机可以访问该 datastore。
- 新增或修改文件时，更新源目录并重新构建。多台共用时优先上传带版本号的新版 ISO，逐台在线换版。若必须沿用原文件名，先确认所有使用该 ISO 的 VM 已解除占用，再替换并回读校验，避免挂载文件锁。
- 临时分发结束后，按计划断开 ISO 并恢复已记录的原光驱配置，再读回验收。连接状态不明时先核对 VM 和 backing，避免盲目重试。只有在确认旧镜像无人使用且获得删除授权后才清理 datastore 文件。

[Broadcom 光驱设置说明](https://knowledge.broadcom.com/external/article/414005/some-of-the-disks-of-the-virtual-machine.html) · [已挂载 ISO 文件锁](https://knowledge.broadcom.com/external/article/442513/iso-download-from-vsphere-datastore-fail.html)
