terraform {
  required_version = ">= 1.9"

  required_providers {
    hyperv = {
      source  = "taliesins/hyperv"
      version = "1.2.1"
    }
    # Zips the NoCloud seed files for hyperv_iso_image, which takes a local zip.
    archive = {
      source  = "hashicorp/archive"
      version = "2.7.1"
    }
  }
}
