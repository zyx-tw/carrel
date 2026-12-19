# Changelog

## [0.5.1](https://github.com/zyx-tw/carrel/compare/freeze-v0.5.0...freeze-v0.5.1) (2026-12-19)


### Refactoring

* drop the snapshot and frozen row moves and the manifest links ([#2000](https://github.com/zyx-tw/carrel/issues/2000)) ([9c7da32](https://github.com/zyx-tw/carrel/commit/9c7da3292f5142ece1db4df3bde9d2e83bde1b0a))
* plugins keep their runs through one package ([#2007](https://github.com/zyx-tw/carrel/issues/2007)) ([a0474da](https://github.com/zyx-tw/carrel/commit/a0474dacd79ce01049acee198467962c8e5539c2))
* plugins keep their runs through the public SDK ([#2055](https://github.com/zyx-tw/carrel/issues/2055)) ([07eb0e0](https://github.com/zyx-tw/carrel/commit/07eb0e002d0746ced193f6668397ab8035c69419))
* plugins share one listen and serve ([#2002](https://github.com/zyx-tw/carrel/issues/2002)) ([53ff57f](https://github.com/zyx-tw/carrel/commit/53ff57f71b73c6e12ca92c282986c996cb27bfd1))
* take the plugin protocol from the public SDK ([#2016](https://github.com/zyx-tw/carrel/issues/2016)) ([5190085](https://github.com/zyx-tw/carrel/commit/5190085b934a1913f35a21913d30d8f9b7d35782))

## [0.5.0](https://github.com/zyx-tw/carrel/compare/freeze-v0.4.1...freeze-v0.5.0) (2026-12-10)


### Features

* **plugins:** backups noted under a former site name stay the site's ([#1688](https://github.com/zyx-tw/carrel/issues/1688)) ([#1691](https://github.com/zyx-tw/carrel/issues/1691)) ([55335b8](https://github.com/zyx-tw/carrel/commit/55335b8c0b560be7584682b3ae22b0d2e8557e84))

## [0.4.1](https://github.com/NYCU-WinLab/carrel/compare/freeze-v0.4.0...freeze-v0.4.1) (2026-12-04)


### Bug fixes

* **freeze:** name a disabled storage when the thaw's backup list fails ([#1263](https://github.com/NYCU-WinLab/carrel/issues/1263)) ([#1319](https://github.com/NYCU-WinLab/carrel/issues/1319)) ([16bcd58](https://github.com/NYCU-WinLab/carrel/commit/16bcd58bc3993da97aaeb066f6d05330b70ed1e7))

## [0.4.0](https://github.com/NYCU-WinLab/carrel/compare/freeze-v0.3.0...freeze-v0.4.0) (2026-12-02)


### Features

* **freeze:** keep thawing from a backup storage the site moved away from ([#1262](https://github.com/NYCU-WinLab/carrel/issues/1262)) ([0d9ba83](https://github.com/NYCU-WinLab/carrel/commit/0d9ba83eb91b6abf6b509f1ff558ff3a66a6d8a6))

## [0.3.0](https://github.com/NYCU-WinLab/carrel/compare/freeze-v0.2.0...freeze-v0.3.0) (2026-11-29)


### Features

* **freeze:** freeze to a backup storage that is no Proxmox Backup Server ([#1009](https://github.com/NYCU-WinLab/carrel/issues/1009)) ([9eaae5c](https://github.com/NYCU-WinLab/carrel/commit/9eaae5c94a067b0406e1863993d6926ec87f6f8d))
* **freeze:** restore thawed machines into the pool ([#997](https://github.com/NYCU-WinLab/carrel/issues/997)) ([f7b2c15](https://github.com/NYCU-WinLab/carrel/commit/f7b2c15addfb8abebb6c2d5af9d1b54ff355af76))


### Bug fixes

* **freeze:** a thaw returns after the verified restore and keeps the backup ([#973](https://github.com/NYCU-WinLab/carrel/issues/973)) ([74981ac](https://github.com/NYCU-WinLab/carrel/commit/74981ac3f06d3446c2738965ba0cd937673852c2))
* **freeze:** accept storage IDs with an upper-case first letter ([#1019](https://github.com/NYCU-WinLab/carrel/issues/1019)) ([9e1feef](https://github.com/NYCU-WinLab/carrel/commit/9e1feef6e6fa38614b1f882f42d2fa3a1271e95e))
* **freeze:** follow a backup's removal task and count a failed one as kept ([#1010](https://github.com/NYCU-WinLab/carrel/issues/1010)) ([0069776](https://github.com/NYCU-WinLab/carrel/commit/0069776a9ac4c15ed1194d5496ea8d9d10c39a52))
* **freeze:** send remove=0 with the freeze backup so it prunes nothing ([#1016](https://github.com/NYCU-WinLab/carrel/issues/1016)) ([9eb629f](https://github.com/NYCU-WinLab/carrel/commit/9eb629f5353b74834544a50343098115077b8ad2))

## [0.2.0](https://github.com/NYCU-WinLab/carrel/compare/freeze-v0.1.0...freeze-v0.2.0) (2026-11-29)


### Features

* run freeze and thaw in the freeze plugin ([#941](https://github.com/NYCU-WinLab/carrel/issues/941)) ([f1ad6ad](https://github.com/NYCU-WinLab/carrel/commit/f1ad6addc1114ff58b670bd99fff1bf4843c9929))

## 0.1.0 (2026-11-28)


### Features

* **freeze:** freeze plugin skeleton with Describe and Probe ([#733](https://github.com/NYCU-WinLab/carrel/issues/733)) ([767db9a](https://github.com/NYCU-WinLab/carrel/commit/767db9a488326ef333021a0250307c4e600b9d85))
* **freeze:** machine_freeze through the Proxmox HTTP API ([#735](https://github.com/NYCU-WinLab/carrel/issues/735)) ([bc5c7b1](https://github.com/NYCU-WinLab/carrel/commit/bc5c7b11779468986b680bc55dfe2e5dd5eaea59))
* **freeze:** machine_thaw, frozen delete and backup sweep ([#739](https://github.com/NYCU-WinLab/carrel/issues/739)) ([631811a](https://github.com/NYCU-WinLab/carrel/commit/631811aacd409af41f85e79f4e140b680549f0b2))

## Changelog
