# Builds a base VHDX (Dynamic, gen2-bootable) from the official Debian cloud raw image on the Hyper-V host.
# Hyper-V cannot take Debian's raw/qcow2 directly and Convert-VHD rejects raw with a footer (0xC03A001A),
# so the raw GPT image is streamed into an empty Dynamic VHDX through its physical drive handle.
# Idempotent: does nothing when the VHDX already exists. Run by Terraform over WinRM (host.tf).
param(
  [Parameter(Mandatory = $true)][string]$Url,
  [Parameter(Mandatory = $true)][string]$Sha512,
  [Parameter(Mandatory = $true)][string]$Vhdx,
  [Parameter(Mandatory = $true)][long]$SizeGB
)
$ErrorActionPreference = 'Stop'
if (Test-Path $Vhdx) { return }

$work = "$Vhdx.work"
$part = $Vhdx -replace '\.vhdx$', '.part.vhdx'
Remove-Item -Recurse -Force $work, $part -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path $work | Out-Null

$tar = Join-Path $work 'image.tar.xz'
& curl.exe -fsSL -o $tar $Url
if ($LASTEXITCODE -ne 0) { throw "download failed: $LASTEXITCODE" }
if ((Get-FileHash -Algorithm SHA512 $tar).Hash -ne $Sha512.ToUpper()) { throw 'SHA512 mismatch' }
& tar.exe -xf $tar -C $work disk.raw
if ($LASTEXITCODE -ne 0) { throw "tar failed: $LASTEXITCODE" }
$raw = Join-Path $work 'disk.raw'
$rawLength = (Get-Item $raw).Length
if ($rawLength -gt $SizeGB * 1GB) { throw "image ($rawLength bytes) is larger than disk_gb" }

Add-Type -TypeDefinition @"
using System;
using System.IO;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public class RawDiskWriter {
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Auto)]
    static extern SafeFileHandle CreateFile(string name, uint access, uint share,
        IntPtr security, uint disposition, uint flags, IntPtr template);

    // Zero blocks are skipped (seek) so the Dynamic VHDX stays sparse.
    public static void Copy(string src, string dstDevice) {
        const uint GENERIC_WRITE = 0x40000000, SHARE_RW = 3, OPEN_EXISTING = 3;
        const uint WRITE_THROUGH = 0x80000000, NO_BUFFERING = 0x20000000;
        using (var h = CreateFile(dstDevice, GENERIC_WRITE, SHARE_RW, IntPtr.Zero, OPEN_EXISTING, WRITE_THROUGH | NO_BUFFERING, IntPtr.Zero)) {
            if (h.IsInvalid) throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
            using (var dst = new FileStream(h, FileAccess.Write, 4 * 1024 * 1024))
            using (var s = new FileStream(src, FileMode.Open, FileAccess.Read, FileShare.Read, 4 * 1024 * 1024)) {
                var buf = new byte[4 * 1024 * 1024];
                int n;
                while ((n = s.Read(buf, 0, buf.Length)) > 0) {
                    bool zero = true;
                    for (int i = 0; i < n; i++) { if (buf[i] != 0) { zero = false; break; } }
                    if (zero) dst.Seek(n, SeekOrigin.Current); else dst.Write(buf, 0, n);
                }
                dst.Flush();
            }
        }
    }
}
"@

New-VHD -Path $part -SizeBytes ($SizeGB * 1GB) -Dynamic | Out-Null
$disk = Mount-VHD -Path $part -NoDriveLetter -PassThru
try {
  Set-Disk -Number $disk.DiskNumber -IsOffline $true -ErrorAction SilentlyContinue
  [RawDiskWriter]::Copy($raw, "\\.\PhysicalDrive$($disk.DiskNumber)")
} finally {
  Dismount-VHD -Path $part
}
Move-Item -Force $part $Vhdx
Remove-Item -Recurse -Force $work
