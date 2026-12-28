# Third-party notices

Rei Nation is licensed under the GNU General Public License, version 3
([LICENSE](LICENSE)). This file lists code it adapts from other projects and
the third-party components shipped in its container images.

## EA Nation Server

The Aries SSC2 password decoder in `internal/protocol/aries/password.go` is a
Go adaptation of the `CryptSSC2` and `LobbyTagField` code from
[EA Nation Server](https://github.com/a-blondel/ea-nation-server), and its test
uses a public upstream test vector. EA Nation Server is distributed under the
GNU General Public License, version 3, the same license as Rei Nation; the
full text is in [LICENSE](LICENSE). The file carries
`SPDX-License-Identifier: GPL-3.0-only`.

## renwspy and OpenSpy

The Battlefield 2142 title (`internal/games/bf2142`) and the SSL 3.0 server
(`internal/protocol/ssl3`, with `tests/support/ssl3test`) are ported from
[renwspy](https://github.com/dead-game-entrepreneurs/renwspy), the project
owner's GameSpy revival, which ported the FESL handlers, the string crypter
and the country table from [OpenSpy](https://github.com/openspy)
(openspy-core and openspy-web-backend). The OpenSpy repositories carry no
license file; their maintainer, CHC, gave permission in December 2026 for
renwspy, including the code ported from OpenSpy, to be licensed under the GNU
General Public License, version 3, the same license as Rei Nation; the full
text is in [LICENSE](LICENSE).

## Projects credited as references

The README credits [Breakin-In](https://github.com/riperiperi/Breakin-In)
(Apache-2.0), [mohh-master-server](https://github.com/a-blondel/mohh-master-server),
mrsavage0789's NASCAR Thunder 2004 research and
[Quetzal](https://github.com/dead-game-entrepreneurs/quetzal) as references.
The Sims Bustin' Out adapter (`internal/games/tsbo`) is a new Go
implementation that follows Breakin-In's wire field choices, default values
and neighbourhood room list; no Breakin-In source is copied. Breakin-In is
licensed under the Apache License 2.0, which is compatible with GPLv3; its
text is in the [upstream repository](https://github.com/riperiperi/Breakin-In/blob/master/LICENSE).
Only the code above is recorded as adapted; add a section here, with the
original notice, whenever code from another project is copied or ported. The
GoldenEye relay protocol (`internal/games/gera/relay`) was ported from the
project owner's own TimeSplitters relay.

## Go standard library

The binaries are built with the Go toolchain and include the Go standard
library, Copyright 2009 The Go Authors, under a BSD-3-Clause license. The
container images ship that license at `/licenses/Go-LICENSE.txt`, next to this
file and the project's `LICENSE`.

## Go module dependencies

The server image contains one statically linked binary, `rei-nation`; the
`tsfp-relay` image and the separately built `rei-relay` link no third-party
modules (`go list -deps` for each command). The table lists the Go modules
compiled into `rei-nation`, with the versions pinned in `go.mod`.

| Module | Version | License | Copyright |
| --- | --- | --- | --- |
| github.com/jackc/pgx/v5 | v5.13.0 | MIT | Copyright (c) 2013-2021 Jack Christensen |
| github.com/jackc/pgpassfile | v1.0.0 | MIT | Copyright (c) 2019 Jack Christensen |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | MIT | Copyright (c) 2020 Jack Christensen |
| github.com/jackc/puddle/v2 | v2.2.3 | MIT | Copyright (c) 2018 Jack Christensen |
| golang.org/x/crypto | v0.59.0 | BSD-3-Clause, with Google's additional patent grant (`PATENTS`) | Copyright 2009 The Go Authors |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause, with `PATENTS` grant | Copyright 2009 The Go Authors |
| golang.org/x/text | v0.44.0 | BSD-3-Clause, with `PATENTS` grant | Copyright 2009 The Go Authors |

`go.mod` also lists modules used only by tests, which are not compiled into
any binary: github.com/stretchr/testify and its dependencies, and
github.com/santhosh-tekuri/jsonschema/v6 v6.0.3 (Apache-2.0, by Santhosh
Kumar Tekuri; its license file names no copyright line), which `tests/support/statstest` uses to validate the
stats document, with its dependency github.com/dlclark/regexp2 v1.11.0 (MIT,
Copyright (c) Doug Clark).

## CA certificates

Both images copy `/etc/ssl/certs/ca-certificates.crt` from the Alpine build
image, so the server and relay can verify TLS peers. It is the Mozilla CA
certificate store, distributed under the Mozilla Public License 2.0
(https://www.mozilla.org/MPL/2.0/); the bundle is used unmodified.

### MIT license text

The MIT-licensed modules above use this text with their own copyright line:

Permission is hereby granted, free of charge, to any person obtaining
a copy of this software and associated documentation files (the
"Software"), to deal in the Software without restriction, including
without limitation the rights to use, copy, modify, merge, publish,
distribute, sublicense, and/or sell copies of the Software, and to
permit persons to whom the Software is furnished to do so, subject to
the following conditions:

The above copyright notice and this permission notice shall be
included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND,
EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF
MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND
NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE
LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION
OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION
WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

### BSD-3-Clause license text

The BSD-licensed modules above and the Go standard library use this text
with their own copyright line; their third condition names "Google LLC".

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google LLC nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.

### Additional patent grant for golang.org/x modules

The golang.org/x modules ship Google's "Additional IP Rights Grant (Patents)",
the same grant that accompanies the Go standard library. It gives a
royalty-free patent license for the Go project's implementation, which
terminates for anyone who brings patent litigation alleging that the
implementation infringes a patent.
