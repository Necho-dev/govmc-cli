# Windows 磁盘扩容、分区与 WinRE

适用于已存在的 Windows VM，目标可以是任意已分配盘符的系统卷或数据卷。分别验收 ESXi 虚拟磁盘总容量、Windows 磁盘识别容量和 Windows 目标卷容量。一个 VMDK 可以有多个分区及盘符，按磁盘号、分区号和偏移确定布局。

## 1. 检测与选方案

- 从 ESXi 核对 Profile、VM ID、电源、VMDK 路径、device key、控制器、置备类型和快照链。刷新或核对 datastore 容量时间，报告当前空闲和预留。在薄置备场景，单列已有未提交容量及新增承诺，按该环境的余量目标判断。本次目标填 VMDK **总容量**。
- Windows 客户机用管理员 PowerShell。通过 GoVMC 执行时，按 [远程控制](remote_control.md) 选择入口和核对焦点。客户机查询和变更分别按已授权范围执行。

```powershell
$driveLetter = (Read-Host 'Target drive letter').Trim().TrimEnd(':').ToUpperInvariant()
if ($driveLetter -notmatch '^[A-Z]$') { throw 'Enter one drive letter' }
$partition = Get-Partition -DriveLetter $driveLetter -ErrorAction Stop
Get-Disk -Number $partition.DiskNumber |
  Select-Object Number, PartitionStyle, Size, LargestFreeExtent
Get-Partition -DiskNumber $partition.DiskNumber | Sort-Object Offset |
  Format-Table PartitionNumber, DriveLetter, Type, Offset, Size, IsBoot, IsSystem, IsActive
Get-Volume -DriveLetter $driveLetter | Select-Object FileSystem, HealthStatus, Size, SizeRemaining
Get-PartitionSupportedSize -DriveLetter $driveLetter | Select-Object SizeMin, SizeMax
manage-bde -status "${driveLetter}:"
```

| 实际布局或目标 | 处理方式 |
|---|---|
| 目标卷后已有相邻未分配空间 | 直接按第 3 节扩分区。新增空间在磁盘末尾时，先核对中间是否还有其他分区。 |
| 只想在资源管理器隐藏恢复卷 | 核实程序及脚本不依赖恢复卷盘符后，可用 `Remove-PartitionAccessPath` 移除盘符。分区仍在原位，日后扩相邻卷时仍需检查空间位置。 |
| WinRE 分区位于目标卷和新增空间之间 | 可在磁盘尾部重建无盘符的独立 WinRE。结合镜像大小和更新空间需求预留容量。按实际 MBR 或 GPT 类型重建。 |
| 明确要把 WinRE 迁入 Windows 系统卷 | 按第 2 节识别实际系统卷并复核加密、备份和分区授权。独立 WinRE 是微软推荐布局。 |

`reagentc /info` 的设备路径与分区号是 WinRE 位置的依据。带盘符的 NTFS 分区也可能承载 WinRE；其文件系统或分区类型单独不足以判断用途。引导分区、OEM 分区及用途不明的卷需单独识别。

## 2. 将 WinRE 迁入 Windows 系统卷

1. **备份与核对。** 从 `$env:SystemDrive` 识别实际 Windows 卷，用第 1 节的查询核对其盘符、分区、可用空间和加密状态。此路径要求系统卷完全未加密，受 BitLocker 保护的卷无法承载供 BitLocker 恢复使用的 WinRE 镜像。确认原 WinRE 已启用，记录位置、分区大小和关键属性，检查旧卷的业务文件及盘符依赖。保留可恢复的镜像副本并比对 SHA-256，例如用 `Get-FileHash -Algorithm SHA256`。`reagentc /disable` 可能把现用镜像搬到 Windows 默认恢复目录，与暂存副本同时占用系统卷空间。预算过渡状态的余量，必要时使用已授权的独立备份存储。遇到重复镜像，先核对路径和哈希，再处理多余副本。
2. **注册并验证引导位置。** 在管理员终端依次执行 `reagentc /disable`、`reagentc /setreimage /path <系统卷上含 winre.wim 的暂存目录>`、`reagentc /enable`，并逐步检查退出码。回读 `reagentc /info`，确认 `Enabled` 和系统卷对应的设备路径。Windows 可能把镜像转到系统卷下的 `\Recovery\WindowsRE`，按最终路径校验哈希。用 `bcdedit /enum all` 核对恢复启动项的 ramdisk 镜像和 `boot.sdi` 设备都指向系统卷。路径或校验不符时，保留旧分区并恢复原 WinRE 注册。
3. **实际启动。** 按授权执行 `reagentc /boottore` 并正常重启。用控制台看到 WinRE 菜单后，核实焦点在「继续使用 Windows」，再选择返回。进入正常桌面后复查 WinRE 位置。报告中区分“状态为 Enabled”和“实际启动成功”。
4. **按范围收尾。** 仅做迁移或启动测试时，按授权决定是否恢复原 WinRE 位置，恢复后核对 `Enabled`、路径和镜像哈希。明确授权永久删除旧恢复分区时，在实际 WinRE 启动和正常返回 Windows 均成功后，重新核对 VM、磁盘号、分区号、容量、原卷用途及引导、系统、活动标志，再删除已核实的旧分区。删除后确认原引导分区仍在，WinRE 仍指向系统卷。后续要扩卷时，再检查未分配空间是否紧邻该目标卷。清理本次暂存文件前先核对最终镜像和备份状态。

## 3. 扩 VMDK 与 Windows 卷

1. 按 [ESXi 硬件扩容](hot_expand.md) 核对控制器、快照和可用入口。需要停机时，在维护窗口正常关闭 Windows，ESXi 回读为 `poweredOff` 后再改 VMDK。CLI `vm edit` 的 `expandDisks` 使用回读的 device key 和目标总容量（MiB，1 GiB = 1024 MiB）。从 ESXi 读回新容量后启动 Windows。
2. Windows 内回读目标磁盘总容量和分区顺序。若系统尚未识别新大小，可在授权范围内刷新存储缓存或重新扫描磁盘，并再次查询。确认新空间和目标卷相邻后，用同一会话读取的 `SizeMax` 扩到授权目标。还要在盘尾重建独立 WinRE 时，按方案留出所需空间。

```powershell
# 延续第 1 节核实的 $driveLetter，并已授权使用全部相邻空间
$partition = Get-Partition -DriveLetter $driveLetter -ErrorAction Stop
$limit = Get-PartitionSupportedSize -DriveLetter $driveLetter -ErrorAction Stop
if ($limit.SizeMax -gt $partition.Size) {
    Resize-Partition -DriveLetter $driveLetter -Size $limit.SizeMax -ErrorAction Stop
}
Get-Volume -DriveLetter $driveLetter | Select-Object FileSystem, HealthStatus, Size, SizeRemaining
```

3. **验收。** 记录 VMDK 总容量、Windows 磁盘和目标卷实际容量、文件系统、剩余空间、卷健康状态及 VM 电源状态。若改过 WinRE，复核启用状态、最终位置、镜像哈希和是否实测启动，注明启动测试发生在删除分区及扩容的哪个阶段。变更影响业务服务时，检查进程或控制中心的**新**心跳及容量上报。

保留独立 WinRE 时，先验证备份和原恢复分区身份，再停用 WinRE。若方案需要移除旧分区，按已授权范围执行。扩目标卷时为新恢复分区预留空间，随后在盘尾按实际 MBR 或 GPT 布局创建 NTFS 恢复分区，重新注册并启用 WinRE。回读位置及镜像后撤掉临时盘符，并按授权验收恢复环境启动。盘符移除和分区删除的影响不同，应分别确认。

[Microsoft 卷扩展](https://learn.microsoft.com/en-us/windows-server/storage/disk-management/extend-a-basic-volume) · [REAgentC](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/reagentc-command-line-options) · [WinRE 布局](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/windows-recovery-environment--windows-re--technical-reference) · [BitLocker 规划](https://learn.microsoft.com/en-us/windows/security/operating-system-security/data-protection/bitlocker/planning-guide) · [重建 WinRE 分区](https://support.microsoft.com/en-us/servicing/os/windows/2023/06/kb5028997-instructions-to-manually-resize-your-partition-to-install-the-winre-update)
