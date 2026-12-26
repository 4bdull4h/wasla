// Copyright (C) 2026 @coder480 (https://t.me/coder480)
// SPDX-License-Identifier: GPL-3.0-or-later
import * as R from 'resedit'; import fs from 'fs';
const exe=R.NtExecutable.from(fs.readFileSync('build/raw.exe')), res=R.NtExecutableResource.from(exe);
R.Resource.IconGroupEntry.replaceIconsForResource(res.entries,1,1033,R.Data.IconFile.from(fs.readFileSync('icon.ico')).icons.map(i=>i.data));
const v=R.Resource.VersionInfo.createEmpty(); v.setFileVersion(1,2,1,0,1033); v.setProductVersion(1,2,1,0,1033);
v.setStringValues({lang:1033,codepage:1200},{CompanyName:'@coder480',LegalCopyright:'(C) 2026 @coder480, GPL-3.0-or-later',ProductName:'Wasla',FileDescription:'Wasla LAN chat',OriginalFilename:'Wasla.exe',FileVersion:'1.2.1',ProductVersion:'1.2.1'}); v.outputToResourceEntries(res.entries);
res.outputResource(exe); fs.writeFileSync('build/Wasla.exe',Buffer.from(exe.generate()));
