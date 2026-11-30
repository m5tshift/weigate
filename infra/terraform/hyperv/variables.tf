variable "winrm_host" {
  description = "Name or address of the stand PC (WinRM HTTPS). Set in a *.tfvars file outside Git."
  type        = string
}

variable "winrm_port" {
  type    = number
  default = 5986
}

variable "winrm_user" {
  type    = string
  default = "Administrator"
}

variable "winrm_password" {
  description = "Password of the WinRM account. Set in a *.tfvars file outside Git."
  type        = string
  sensitive   = true
}

variable "winrm_insecure" {
  description = "Skip TLS verification: the stand PC uses a self-signed certificate."
  type        = bool
  default     = true
}

variable "switch_name" {
  type    = string
  default = "weigate-external"
}

variable "net_adapter_name" {
  description = "Ethernet adapter on the stand PC that the External vSwitch binds to."
  type        = string
  default     = "Ethernet"
}

variable "vm_path" {
  type    = string
  default = "D:\\Hyper-V\\VMs"
}

variable "vhd_path" {
  type    = string
  default = "D:\\Hyper-V\\VHDX"
}

variable "iso_dir" {
  description = "Directory on the stand PC where Terraform downloads the ISO files."
  type        = string
  default     = "D:\\ISO"
}

variable "vms" {
  description = "VMs by name: vCPU, static RAM in GB, disk sizes in GB (first is the system disk), static MAC."
  type = map(object({
    vcpu   = number
    ram_gb = number
    disks  = list(number)
    mac    = string
  }))

  validation {
    condition     = alltrue([for v in values(var.vms) : length(v.disks) > 0])
    error_message = "Every VM needs at least one disk."
  }

  validation {
    condition     = alltrue([for v in values(var.vms) : can(regex("^02[0-9A-F]{10}$", v.mac))])
    error_message = "mac: 12 upper-case hex digits without separators, starting with 02 (locally administered)."
  }

  validation {
    condition     = length(distinct([for v in values(var.vms) : v.mac])) == length(var.vms)
    error_message = "MAC addresses must be unique."
  }
}

variable "iso_urls" {
  description = "ISO URL by VM name for the Talos nodes. Written by the talos layer to iso_urls.auto.tfvars.json (output iso_urls, ADR 0008)."
  type        = map(string)

  validation {
    condition     = alltrue([for u in values(var.iso_urls) : startswith(u, "https://")])
    error_message = "ISO URLs must be https."
  }

  validation {
    condition     = toset(concat(keys(var.iso_urls), keys(var.cloud_init == null ? {} : var.cloud_init.addresses))) == toset(keys(var.vms)) && length(setintersection(keys(var.iso_urls), keys(var.cloud_init == null ? {} : var.cloud_init.addresses))) == 0
    error_message = "iso_urls and cloud_init.addresses together must have exactly the keys of vms, without overlap."
  }
}

variable "cloud_init" {
  description = "VMs that boot from the Debian cloud image with a NoCloud seed (lb-*), without an installer. addresses: IPv4 by VM name; the MAC comes from vms. Null when the stand has no such VMs."
  type = object({
    ssh_public_key = string
    user           = optional(string, "debian")
    gateway        = string
    dns            = optional(list(string), [])
    prefix_length  = optional(number, 24)
    addresses      = map(string)
  })
  default = null

  validation {
    condition     = var.cloud_init == null ? true : alltrue([for a in values(var.cloud_init.addresses) : can(cidrhost("${a}/32", 0))])
    error_message = "cloud_init.addresses must be IPv4 addresses."
  }

  validation {
    condition     = var.cloud_init == null ? true : startswith(var.cloud_init.ssh_public_key, "ssh-")
    error_message = "cloud_init.ssh_public_key must be a public key line (ssh-ed25519 ...)."
  }
}

variable "debian_image" {
  description = "Debian cloud image (genericcloud, raw in tar.xz) and the size of the base VHDX in GB. The system disk of every cloud_init VM is a copy of it, so the first disk of those VMs in vms must equal disk_gb. Debian does not publish VHD/VHDX."
  type = object({
    url     = string
    sha512  = string
    disk_gb = optional(number, 10)
  })
  default = {
    url    = "https://cloud.debian.org/images/cloud/trixie/20261130-2678/debian-13-genericcloud-amd64-20261130-2678.tar.xz"
    sha512 = "3a12c401679dadb7c2119a590e69230118ddfecf4641be77af51e05c30c7bf248f5e79419fdd5fc5ef627a8743e06cbf5f8d2d99872367d0b5401f778d79e5ba"
  }

  validation {
    condition     = startswith(var.debian_image.url, "https://") && endswith(var.debian_image.url, ".tar.xz")
    error_message = "debian_image.url must be an https link to a .tar.xz."
  }

  validation {
    condition = alltrue([
      for name, vm in var.vms : vm.disks[0] == var.debian_image.disk_gb
      if var.cloud_init != null && contains(keys(var.cloud_init.addresses), name)
    ])
    error_message = "The first disk of every cloud_init VM must equal debian_image.disk_gb."
  }
}

variable "iso_sha256" {
  description = "Optional SHA256 of the Talos ISO by URL. When set, the download is verified."
  type        = map(string)
  default     = {}
}
