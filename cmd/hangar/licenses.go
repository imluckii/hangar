package main

// Licence and notice texts embedded in the binary. `hangar notices` prints
// the third-party notice inventory byte for byte. The copies here are
// generated from LICENSE, NOTICE and THIRD-PARTY.md at the repository root;
// internal/config/documentation_test.go compares them so the binary can never
// ship a stale notice while the checked-in files disagree.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

const noticesUsage = `usage: hangar notices [-license|-notice|-third-party|-all]

Print the notice inventory embedded in this binary.

  (no flag)      THIRD-PARTY.md, byte for byte
  -license       the Apache License 2.0 text (LICENSE)
  -notice        the project NOTICE
  -third-party   THIRD-PARTY.md
  -all           LICENSE, NOTICE and THIRD-PARTY.md with headings
`

// cmdNotices implements `hangar notices`. E5 wires it from main.go as:
//
//	case "notices":
//		err = cmdNotices(os.Args[2:])
//
// The no-flag form writes thirdPartyNotice unchanged so
// `hangar notices | cmp - THIRD-PARTY.md` passes.
func cmdNotices(args []string) error {
	fs := flag.NewFlagSet("notices", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	license := fs.Bool("license", false, "print only LICENSE")
	notice := fs.Bool("notice", false, "print only NOTICE")
	thirdParty := fs.Bool("third-party", false, "print only THIRD-PARTY.md")
	all := fs.Bool("all", false, "print all three texts with headings")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, noticesUsage)
	}
	if fs.NArg() != 0 {
		return errors.New(noticesUsage)
	}
	selected := 0
	for _, on := range []bool{*license, *notice, *thirdParty, *all} {
		if on {
			selected++
		}
	}
	if selected == 0 {
		_, err := io.WriteString(os.Stdout, thirdPartyNotice)
		return err
	}
	if selected > 1 {
		return errors.New("hangar notices: choose one of -license, -notice, -third-party or -all")
	}
	switch {
	case *license:
		_, err := io.WriteString(os.Stdout, licenseText)
		return err
	case *notice:
		_, err := io.WriteString(os.Stdout, noticeText)
		return err
	case *thirdParty:
		_, err := io.WriteString(os.Stdout, thirdPartyNotice)
		return err
	default:
		_, err := io.WriteString(os.Stdout, "LICENSE\n\n"+licenseText+"\nNOTICE\n\n"+noticeText+"\nTHIRD-PARTY.md\n\n"+thirdPartyNotice)
		return err
	}
}

// licenseText is LICENSE, the unmodified Apache License 2.0.
const licenseText = "\n" +
	"                                 Apache License\n" +
	"                           Version 2.0, January 2004\n" +
	"                        http://www.apache.org/licenses/\n" +
	"\n" +
	"   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION\n" +
	"\n" +
	"   1. Definitions.\n" +
	"\n" +
	"      \"License\" shall mean the terms and conditions for use, reproduction,\n" +
	"      and distribution as defined by Sections 1 through 9 of this document.\n" +
	"\n" +
	"      \"Licensor\" shall mean the copyright owner or entity authorized by\n" +
	"      the copyright owner that is granting the License.\n" +
	"\n" +
	"      \"Legal Entity\" shall mean the union of the acting entity and all\n" +
	"      other entities that control, are controlled by, or are under common\n" +
	"      control with that entity. For the purposes of this definition,\n" +
	"      \"control\" means (i) the power, direct or indirect, to cause the\n" +
	"      direction or management of such entity, whether by contract or\n" +
	"      otherwise, or (ii) ownership of fifty percent (50%) or more of the\n" +
	"      outstanding shares, or (iii) beneficial ownership of such entity.\n" +
	"\n" +
	"      \"You\" (or \"Your\") shall mean an individual or Legal Entity\n" +
	"      exercising permissions granted by this License.\n" +
	"\n" +
	"      \"Source\" form shall mean the preferred form for making modifications,\n" +
	"      including but not limited to software source code, documentation\n" +
	"      source, and configuration files.\n" +
	"\n" +
	"      \"Object\" form shall mean any form resulting from mechanical\n" +
	"      transformation or translation of a Source form, including but\n" +
	"      not limited to compiled object code, generated documentation,\n" +
	"      and conversions to other media types.\n" +
	"\n" +
	"      \"Work\" shall mean the work of authorship, whether in Source or\n" +
	"      Object form, made available under the License, as indicated by a\n" +
	"      copyright notice that is included in or attached to the work\n" +
	"      (an example is provided in the Appendix below).\n" +
	"\n" +
	"      \"Derivative Works\" shall mean any work, whether in Source or Object\n" +
	"      form, that is based on (or derived from) the Work and for which the\n" +
	"      editorial revisions, annotations, elaborations, or other modifications\n" +
	"      represent, as a whole, an original work of authorship. For the purposes\n" +
	"      of this License, Derivative Works shall not include works that remain\n" +
	"      separable from, or merely link (or bind by name) to the interfaces of,\n" +
	"      the Work and Derivative Works thereof.\n" +
	"\n" +
	"      \"Contribution\" shall mean any work of authorship, including\n" +
	"      the original version of the Work and any modifications or additions\n" +
	"      to that Work or Derivative Works thereof, that is intentionally\n" +
	"      submitted to Licensor for inclusion in the Work by the copyright owner\n" +
	"      or by an individual or Legal Entity authorized to submit on behalf of\n" +
	"      the copyright owner. For the purposes of this definition, \"submitted\"\n" +
	"      means any form of electronic, verbal, or written communication sent\n" +
	"      to the Licensor or its representatives, including but not limited to\n" +
	"      communication on electronic mailing lists, source code control systems,\n" +
	"      and issue tracking systems that are managed by, or on behalf of, the\n" +
	"      Licensor for the purpose of discussing and improving the Work, but\n" +
	"      excluding communication that is conspicuously marked or otherwise\n" +
	"      designated in writing by the copyright owner as \"Not a Contribution.\"\n" +
	"\n" +
	"      \"Contributor\" shall mean Licensor and any individual or Legal Entity\n" +
	"      on behalf of whom a Contribution has been received by Licensor and\n" +
	"      subsequently incorporated within the Work.\n" +
	"\n" +
	"   2. Grant of Copyright License. Subject to the terms and conditions of\n" +
	"      this License, each Contributor hereby grants to You a perpetual,\n" +
	"      worldwide, non-exclusive, no-charge, royalty-free, irrevocable\n" +
	"      copyright license to reproduce, prepare Derivative Works of,\n" +
	"      publicly display, publicly perform, sublicense, and distribute the\n" +
	"      Work and such Derivative Works in Source or Object form.\n" +
	"\n" +
	"   3. Grant of Patent License. Subject to the terms and conditions of\n" +
	"      this License, each Contributor hereby grants to You a perpetual,\n" +
	"      worldwide, non-exclusive, no-charge, royalty-free, irrevocable\n" +
	"      (except as stated in this section) patent license to make, have made,\n" +
	"      use, offer to sell, sell, import, and otherwise transfer the Work,\n" +
	"      where such license applies only to those patent claims licensable\n" +
	"      by such Contributor that are necessarily infringed by their\n" +
	"      Contribution(s) alone or by combination of their Contribution(s)\n" +
	"      with the Work to which such Contribution(s) was submitted. If You\n" +
	"      institute patent litigation against any entity (including a\n" +
	"      cross-claim or counterclaim in a lawsuit) alleging that the Work\n" +
	"      or a Contribution incorporated within the Work constitutes direct\n" +
	"      or contributory patent infringement, then any patent licenses\n" +
	"      granted to You under this License for that Work shall terminate\n" +
	"      as of the date such litigation is filed.\n" +
	"\n" +
	"   4. Redistribution. You may reproduce and distribute copies of the\n" +
	"      Work or Derivative Works thereof in any medium, with or without\n" +
	"      modifications, and in Source or Object form, provided that You\n" +
	"      meet the following conditions:\n" +
	"\n" +
	"      (a) You must give any other recipients of the Work or\n" +
	"          Derivative Works a copy of this License; and\n" +
	"\n" +
	"      (b) You must cause any modified files to carry prominent notices\n" +
	"          stating that You changed the files; and\n" +
	"\n" +
	"      (c) You must retain, in the Source form of any Derivative Works\n" +
	"          that You distribute, all copyright, patent, trademark, and\n" +
	"          attribution notices from the Source form of the Work,\n" +
	"          excluding those notices that do not pertain to any part of\n" +
	"          the Derivative Works; and\n" +
	"\n" +
	"      (d) If the Work includes a \"NOTICE\" text file as part of its\n" +
	"          distribution, then any Derivative Works that You distribute must\n" +
	"          include a readable copy of the attribution notices contained\n" +
	"          within such NOTICE file, excluding those notices that do not\n" +
	"          pertain to any part of the Derivative Works, in at least one\n" +
	"          of the following places: within a NOTICE text file distributed\n" +
	"          as part of the Derivative Works; within the Source form or\n" +
	"          documentation, if provided along with the Derivative Works; or,\n" +
	"          within a display generated by the Derivative Works, if and\n" +
	"          wherever such third-party notices normally appear. The contents\n" +
	"          of the NOTICE file are for informational purposes only and\n" +
	"          do not modify the License. You may add Your own attribution\n" +
	"          notices within Derivative Works that You distribute, alongside\n" +
	"          or as an addendum to the NOTICE text from the Work, provided\n" +
	"          that such additional attribution notices cannot be construed\n" +
	"          as modifying the License.\n" +
	"\n" +
	"      You may add Your own copyright statement to Your modifications and\n" +
	"      may provide additional or different license terms and conditions\n" +
	"      for use, reproduction, or distribution of Your modifications, or\n" +
	"      for any such Derivative Works as a whole, provided Your use,\n" +
	"      reproduction, and distribution of the Work otherwise complies with\n" +
	"      the conditions stated in this License.\n" +
	"\n" +
	"   5. Submission of Contributions. Unless You explicitly state otherwise,\n" +
	"      any Contribution intentionally submitted for inclusion in the Work\n" +
	"      by You to the Licensor shall be under the terms and conditions of\n" +
	"      this License, without any additional terms or conditions.\n" +
	"      Notwithstanding the above, nothing herein shall supersede or modify\n" +
	"      the terms of any separate license agreement you may have executed\n" +
	"      with Licensor regarding such Contributions.\n" +
	"\n" +
	"   6. Trademarks. This License does not grant permission to use the trade\n" +
	"      names, trademarks, service marks, or product names of the Licensor,\n" +
	"      except as required for reasonable and customary use in describing the\n" +
	"      origin of the Work and reproducing the content of the NOTICE file.\n" +
	"\n" +
	"   7. Disclaimer of Warranty. Unless required by applicable law or\n" +
	"      agreed to in writing, Licensor provides the Work (and each\n" +
	"      Contributor provides its Contributions) on an \"AS IS\" BASIS,\n" +
	"      WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or\n" +
	"      implied, including, without limitation, any warranties or conditions\n" +
	"      of TITLE, NON-INFRINGEMENT, MERCHANTABILITY, or FITNESS FOR A\n" +
	"      PARTICULAR PURPOSE. You are solely responsible for determining the\n" +
	"      appropriateness of using or redistributing the Work and assume any\n" +
	"      risks associated with Your exercise of permissions under this License.\n" +
	"\n" +
	"   8. Limitation of Liability. In no event and under no legal theory,\n" +
	"      whether in tort (including negligence), contract, or otherwise,\n" +
	"      unless required by applicable law (such as deliberate and grossly\n" +
	"      negligent acts) or agreed to in writing, shall any Contributor be\n" +
	"      liable to You for damages, including any direct, indirect, special,\n" +
	"      incidental, or consequential damages of any character arising as a\n" +
	"      result of this License or out of the use or inability to use the\n" +
	"      Work (including but not limited to damages for loss of goodwill,\n" +
	"      work stoppage, computer failure or malfunction, or any and all\n" +
	"      other commercial damages or losses), even if such Contributor\n" +
	"      has been advised of the possibility of such damages.\n" +
	"\n" +
	"   9. Accepting Warranty or Additional Liability. While redistributing\n" +
	"      the Work or Derivative Works thereof, You may choose to offer,\n" +
	"      and charge a fee for, acceptance of support, warranty, indemnity,\n" +
	"      or other liability obligations and/or rights consistent with this\n" +
	"      License. However, in accepting such obligations, You may act only\n" +
	"      on Your own behalf and on Your sole responsibility, not on behalf\n" +
	"      of any other Contributor, and only if You agree to indemnify,\n" +
	"      defend, and hold each Contributor harmless for any liability\n" +
	"      incurred by, or claims asserted against, such Contributor by reason\n" +
	"      of your accepting any such warranty or additional liability.\n" +
	"\n" +
	"   END OF TERMS AND CONDITIONS\n" +
	"\n" +
	"   APPENDIX: How to apply the Apache License to your work.\n" +
	"\n" +
	"      To apply the Apache License to your work, attach the following\n" +
	"      boilerplate notice, with the fields enclosed by brackets \"[]\"\n" +
	"      replaced with your own identifying information. (Don't include\n" +
	"      the brackets!)  The text should be enclosed in the appropriate\n" +
	"      comment syntax for the file format. We also recommend that a\n" +
	"      file or class name and description of purpose be included on the\n" +
	"      same \"printed page\" as the copyright notice for easier\n" +
	"      identification within third-party archives.\n" +
	"\n" +
	"   Copyright [yyyy] [name of copyright owner]\n" +
	"\n" +
	"   Licensed under the Apache License, Version 2.0 (the \"License\");\n" +
	"   you may not use this file except in compliance with the License.\n" +
	"   You may obtain a copy of the License at\n" +
	"\n" +
	"       http://www.apache.org/licenses/LICENSE-2.0\n" +
	"\n" +
	"   Unless required by applicable law or agreed to in writing, software\n" +
	"   distributed under the License is distributed on an \"AS IS\" BASIS,\n" +
	"   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.\n" +
	"   See the License for the specific language governing permissions and\n" +
	"   limitations under the License.\n"

// noticeText is NOTICE.
const noticeText = "Hangar\n" +
	"Copyright 2026 imluckii\n" +
	"\n" +
	"Hangar is licensed under the Apache License, Version 2.0. The complete\n" +
	"licence text is in LICENSE.\n" +
	"\n" +
	"Hangar includes third-party software and font assets. The required notices,\n" +
	"licence texts and source links are in THIRD-PARTY.md, which is also embedded\n" +
	"in the binary and printed by `hangar notices`.\n" +
	"\n" +
	"The names and marks of upstream providers belong to their owners. Hangar is\n" +
	"not affiliated with or endorsed by those providers.\n"

// thirdPartyNotice is THIRD-PARTY.md.
const thirdPartyNotice = "# Third-party notices\n" +
	"\n" +
	"Hangar is licensed under the Apache License, Version 2.0 (see `LICENSE`).\n" +
	"This file lists the third-party components that ship in the release: code\n" +
	"linked into the two Linux binaries, code and assets in the embedded panel,\n" +
	"and the self-hosted fonts. Each entry names the exact version, source,\n" +
	"licence and copyright, and reproduces the required licence text.\n" +
	"\n" +
	"This inventory was reconciled against:\n" +
	"\n" +
	"- the linked Go module graph for both release targets (`go list -deps -json\n" +
	"  ./cmd/hangar` with `GOOS=linux GOARCH=amd64` and `arm64`);\n" +
	"- the production panel dependency graph (`npm ci`, then the Vite bundle in\n" +
	"  `web/dist`, whose runtime modules are `react`, `react-dom`, `scheduler`,\n" +
	"  `react-router`, `react-router-dom`, `cookie` and `set-cookie-parser`);\n" +
	"- the font files in `web/public/assets/fonts` and their upstream SIL OFL\n" +
	"  texts.\n" +
	"\n" +
	"Build-only packages are listed at the end with the reason they are excluded.\n" +
	"They are not shipped in either binary or in the panel bundle.\n" +
	"\n" +
	"`hangar notices` prints this file byte for byte from the binary.\n" +
	"\n" +
	"## Linked Go runtime\n" +
	"**Go toolchain / runtime** \u2014 Go 1.27 (built by the toolchain named in `go.mod`)  \n" +
	"Source: https://go.dev/  \n" +
	"Licence: BSD-3-Clause  \n" +
	"Copyright 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"Copyright 2009 The Go Authors.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google LLC nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"Go PATENTS notice:\n" +
	"\n" +
	"```text\n" +
	"Additional IP Rights Grant (Patents)\n" +
	"\n" +
	"\"This implementation\" means the copyrightable works distributed by\n" +
	"Google as part of the Go project.\n" +
	"\n" +
	"Google hereby grants to You a perpetual, worldwide, non-exclusive,\n" +
	"no-charge, royalty-free, irrevocable (except as stated in this section)\n" +
	"patent license to make, have made, use, offer to sell, sell, import,\n" +
	"transfer and otherwise run, modify and propagate the contents of this\n" +
	"implementation of Go, where such license applies only to those patent\n" +
	"claims, both currently owned or controlled by Google and acquired in\n" +
	"the future, licensable by Google that are necessarily infringed by this\n" +
	"implementation of Go.  This grant does not include claims that would be\n" +
	"infringed only as a consequence of further modification of this\n" +
	"implementation.  If you or your agent or exclusive licensee institute or\n" +
	"order or agree to the institution of patent litigation against any\n" +
	"entity (including a cross-claim or counterclaim in a lawsuit) alleging\n" +
	"that this implementation of Go or any code incorporated within this\n" +
	"implementation of Go constitutes direct or contributory patent\n" +
	"infringement, or inducement of patent infringement, then any patent\n" +
	"rights granted to you under this License for this implementation of Go\n" +
	"shall terminate as of the date such litigation is filed.\n" +
	"```\n" +
	"\n" +
	"## Go modules linked into the binaries\n" +
	"\n" +
	"### github.com/coder/websocket v1.8.15\n" +
	"\n" +
	"Source: https://github.com/coder/websocket  \n" +
	"Licence: BSD-2-Clause\n" +
	"\n" +
	"**LICENSE.txt**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2025 Coder\n" +
	"\n" +
	"Permission to use, copy, modify, and distribute this software for any\n" +
	"purpose with or without fee is hereby granted, provided that the above\n" +
	"copyright notice and this permission notice appear in all copies.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\" AND THE AUTHOR DISCLAIMS ALL WARRANTIES\n" +
	"WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF\n" +
	"MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR\n" +
	"ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES\n" +
	"WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN\n" +
	"ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF\n" +
	"OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### github.com/dustin/go-humanize v1.1.0\n" +
	"\n" +
	"Source: https://github.com/dustin/go-humanize  \n" +
	"Licence: MIT\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2005-2008  Dustin Sallings <dustin@spy.net>\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in\n" +
	"all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"\n" +
	"<http://www.opensource.org/licenses/mit-license.php>\n" +
	"```\n" +
	"\n" +
	"### github.com/fsnotify/fsnotify v1.10.1\n" +
	"\n" +
	"Source: https://github.com/fsnotify/fsnotify  \n" +
	"Licence: BSD-3-Clause\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright \u00a9 2012 The Go Authors. All rights reserved.\n" +
	"Copyright \u00a9 fsnotify Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without modification,\n" +
	"are permitted provided that the following conditions are met:\n" +
	"\n" +
	"* Redistributions of source code must retain the above copyright notice, this\n" +
	"  list of conditions and the following disclaimer.\n" +
	"* Redistributions in binary form must reproduce the above copyright notice, this\n" +
	"  list of conditions and the following disclaimer in the documentation and/or\n" +
	"  other materials provided with the distribution.\n" +
	"* Neither the name of Google Inc. nor the names of its contributors may be used\n" +
	"  to endorse or promote products derived from this software without specific\n" +
	"  prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS \"AS IS\" AND\n" +
	"ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED\n" +
	"WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE\n" +
	"DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT OWNER OR CONTRIBUTORS BE LIABLE FOR\n" +
	"ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES\n" +
	"(INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES;\n" +
	"LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON\n" +
	"ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS\n" +
	"SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"### github.com/google/uuid v1.6.0\n" +
	"\n" +
	"Source: https://github.com/google/uuid  \n" +
	"Licence: BSD-3-Clause\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2009,2014 Google Inc. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google Inc. nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"### github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec\n" +
	"\n" +
	"Source: https://github.com/remyoudompheng/bigfft  \n" +
	"Licence: BSD-3-Clause\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2012 The Go Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google Inc. nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"### golang.org/x/crypto v0.58.0\n" +
	"\n" +
	"Source: https://cs.opensource.google/go/x/crypto  \n" +
	"Licence: BSD-3-Clause\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright 2009 The Go Authors.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google LLC nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"### golang.org/x/sys v0.49.0\n" +
	"\n" +
	"Source: https://cs.opensource.google/go/x/sys  \n" +
	"Licence: BSD-3-Clause\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright 2009 The Go Authors.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google LLC nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"### golang.org/x/term v0.47.0\n" +
	"\n" +
	"Source: https://cs.opensource.google/go/x/term  \n" +
	"Licence: BSD-3-Clause\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright 2009 The Go Authors.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google LLC nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"### gopkg.in/yaml.v3 v3.0.1\n" +
	"\n" +
	"Source: https://github.com/go-yaml/yaml/tree/v3  \n" +
	"Licence: MIT and Apache-2.0\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"\n" +
	"This project is covered by two different licenses: MIT and Apache.\n" +
	"\n" +
	"#### MIT License ####\n" +
	"\n" +
	"The following files were ported to Go from C files of libyaml, and thus\n" +
	"are still covered by their original MIT license, with the additional\n" +
	"copyright staring in 2011 when the project was ported over:\n" +
	"\n" +
	"    apic.go emitterc.go parserc.go readerc.go scannerc.go\n" +
	"    writerc.go yamlh.go yamlprivateh.go\n" +
	"\n" +
	"Copyright (c) 2006-2010 Kirill Simonov\n" +
	"Copyright (c) 2006-2011 Kirill Simonov\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy of\n" +
	"this software and associated documentation files (the \"Software\"), to deal in\n" +
	"the Software without restriction, including without limitation the rights to\n" +
	"use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies\n" +
	"of the Software, and to permit persons to whom the Software is furnished to do\n" +
	"so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"\n" +
	"### Apache License ###\n" +
	"\n" +
	"All the remaining project files are covered by the Apache license:\n" +
	"\n" +
	"Copyright (c) 2011-2019 Canonical Ltd\n" +
	"\n" +
	"Licensed under the Apache License, Version 2.0 (the \"License\");\n" +
	"you may not use this file except in compliance with the License.\n" +
	"You may obtain a copy of the License at\n" +
	"\n" +
	"    http://www.apache.org/licenses/LICENSE-2.0\n" +
	"\n" +
	"Unless required by applicable law or agreed to in writing, software\n" +
	"distributed under the License is distributed on an \"AS IS\" BASIS,\n" +
	"WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.\n" +
	"See the License for the specific language governing permissions and\n" +
	"limitations under the License.\n" +
	"```\n" +
	"**NOTICE**\n" +
	"\n" +
	"```text\n" +
	"Copyright 2011-2016 Canonical Ltd.\n" +
	"\n" +
	"Licensed under the Apache License, Version 2.0 (the \"License\");\n" +
	"you may not use this file except in compliance with the License.\n" +
	"You may obtain a copy of the License at\n" +
	"\n" +
	"    http://www.apache.org/licenses/LICENSE-2.0\n" +
	"\n" +
	"Unless required by applicable law or agreed to in writing, software\n" +
	"distributed under the License is distributed on an \"AS IS\" BASIS,\n" +
	"WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.\n" +
	"See the License for the specific language governing permissions and\n" +
	"limitations under the License.\n" +
	"```\n" +
	"\n" +
	"### modernc.org/libc v1.79.0\n" +
	"\n" +
	"Source: https://gitlab.com/cznic/libc  \n" +
	"Licence: BSD-3-Clause (bundled third-party notices included)\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2017 The Libc Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the names of the authors nor the names of the\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"**LICENSE-3RD-PARTY.md**\n" +
	"\n" +
	"```text\n" +
	"# Third-Party Software Notices\n" +
	"\n" +
	"This repository contains code and assets acquired from third-party sources.\n" +
	"While the main project is licensed under the BSD-3 License, the components\n" +
	"listed below are subject to their own specific license terms and copyright\n" +
	"notices.\n" +
	"\n" +
	"The following is a list of third-party software included in this repository,\n" +
	"their locations, and their respective licenses.\n" +
	"\n" +
	"\n" +
	"----\n" +
	"\n" +
	"## Go\n" +
	"\n" +
	"* **URL:** https://github.com/golang/go\n" +
	"----\n" +
	"\n" +
	"Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google Inc. nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"\n" +
	"----\n" +
	"\n" +
	"## musl libc\n" +
	"\n" +
	"* **URL:** https://musl.libc.org/\n" +
	"\n" +
	"----\n" +
	"\n" +
	"musl as a whole is licensed under the following standard MIT license:\n" +
	"\n" +
	"----------------------------------------------------------------------\n" +
	"Copyright \u00a9 2005-2020 Rich Felker, et al.\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of this software and associated documentation files (the\n" +
	"\"Software\"), to deal in the Software without restriction, including\n" +
	"without limitation the rights to use, copy, modify, merge, publish,\n" +
	"distribute, sublicense, and/or sell copies of the Software, and to\n" +
	"permit persons to whom the Software is furnished to do so, subject to\n" +
	"the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be\n" +
	"included in all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.\n" +
	"IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY\n" +
	"CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT,\n" +
	"TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE\n" +
	"SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.\n" +
	"----------------------------------------------------------------------\n" +
	"\n" +
	"Authors/contributors include:\n" +
	"\n" +
	"A. Wilcox\n" +
	"Ada Worcester\n" +
	"Alex Dowad\n" +
	"Alex Suykov\n" +
	"Alexander Monakov\n" +
	"Andre McCurdy\n" +
	"Andrew Kelley\n" +
	"Anthony G. Basile\n" +
	"Aric Belsito\n" +
	"Arvid Picciani\n" +
	"Bartosz Brachaczek\n" +
	"Benjamin Peterson\n" +
	"Bobby Bingham\n" +
	"Boris Brezillon\n" +
	"Brent Cook\n" +
	"Chris Spiegel\n" +
	"Cl\u00e9ment Vasseur\n" +
	"Daniel Micay\n" +
	"Daniel Sabogal\n" +
	"Daurnimator\n" +
	"David Carlier\n" +
	"David Edelsohn\n" +
	"Denys Vlasenko\n" +
	"Dmitry Ivanov\n" +
	"Dmitry V. Levin\n" +
	"Drew DeVault\n" +
	"Emil Renner Berthing\n" +
	"Fangrui Song\n" +
	"Felix Fietkau\n" +
	"Felix Janda\n" +
	"Gianluca Anzolin\n" +
	"Hauke Mehrtens\n" +
	"He X\n" +
	"Hiltjo Posthuma\n" +
	"Isaac Dunham\n" +
	"Jaydeep Patil\n" +
	"Jens Gustedt\n" +
	"Jeremy Huntwork\n" +
	"Jo-Philipp Wich\n" +
	"Joakim Sindholt\n" +
	"John Spencer\n" +
	"Julien Ramseier\n" +
	"Justin Cormack\n" +
	"Kaarle Ritvanen\n" +
	"Khem Raj\n" +
	"Kylie McClain\n" +
	"Leah Neukirchen\n" +
	"Luca Barbato\n" +
	"Luka Perkov\n" +
	"M Farkas-Dyck (Strake)\n" +
	"Mahesh Bodapati\n" +
	"Markus Wichmann\n" +
	"Masanori Ogino\n" +
	"Michael Clark\n" +
	"Michael Forney\n" +
	"Mikhail Kremnyov\n" +
	"Natanael Copa\n" +
	"Nicholas J. Kain\n" +
	"orc\n" +
	"Pascal Cuoq\n" +
	"Patrick Oppenlander\n" +
	"Petr Hosek\n" +
	"Petr Skocik\n" +
	"Pierre Carrier\n" +
	"Reini Urban\n" +
	"Rich Felker\n" +
	"Richard Pennington\n" +
	"Ryan Fairfax\n" +
	"Samuel Holland\n" +
	"Segev Finer\n" +
	"Shiz\n" +
	"sin\n" +
	"Solar Designer\n" +
	"Stefan Kristiansson\n" +
	"Stefan O'Rear\n" +
	"Szabolcs Nagy\n" +
	"Timo Ter\u00e4s\n" +
	"Trutz Behn\n" +
	"Valentin Ochs\n" +
	"Will Dietz\n" +
	"William Haddon\n" +
	"William Pitcock\n" +
	"\n" +
	"Portions of this software are derived from third-party works licensed\n" +
	"under terms compatible with the above MIT license:\n" +
	"\n" +
	"The TRE regular expression implementation (src/regex/reg* and\n" +
	"src/regex/tre*) is Copyright \u00a9 2001-2008 Ville Laurikari and licensed\n" +
	"under a 2-clause BSD license (license text in the source files). The\n" +
	"included version has been heavily modified by Rich Felker in 2012, in\n" +
	"the interests of size, simplicity, and namespace cleanliness.\n" +
	"\n" +
	"Much of the math library code (src/math/* and src/complex/*) is\n" +
	"Copyright \u00a9 1993,2004 Sun Microsystems or\n" +
	"Copyright \u00a9 2003-2011 David Schultz or\n" +
	"Copyright \u00a9 2003-2009 Steven G. Kargl or\n" +
	"Copyright \u00a9 2003-2009 Bruce D. Evans or\n" +
	"Copyright \u00a9 2008 Stephen L. Moshier or\n" +
	"Copyright \u00a9 2017-2018 Arm Limited\n" +
	"and labelled as such in comments in the individual source files. All\n" +
	"have been licensed under extremely permissive terms.\n" +
	"\n" +
	"The ARM memcpy code (src/string/arm/memcpy.S) is Copyright \u00a9 2008\n" +
	"The Android Open Source Project and is licensed under a two-clause BSD\n" +
	"license. It was taken from Bionic libc, used on Android.\n" +
	"\n" +
	"The AArch64 memcpy and memset code (src/string/aarch64/*) are\n" +
	"Copyright \u00a9 1999-2019, Arm Limited.\n" +
	"\n" +
	"The implementation of DES for crypt (src/crypt/crypt_des.c) is\n" +
	"Copyright \u00a9 1994 David Burren. It is licensed under a BSD license.\n" +
	"\n" +
	"The implementation of blowfish crypt (src/crypt/crypt_blowfish.c) was\n" +
	"originally written by Solar Designer and placed into the public\n" +
	"domain. The code also comes with a fallback permissive license for use\n" +
	"in jurisdictions that may not recognize the public domain.\n" +
	"\n" +
	"The smoothsort implementation (src/stdlib/qsort.c) is Copyright \u00a9 2011\n" +
	"Valentin Ochs and is licensed under an MIT-style license.\n" +
	"\n" +
	"The x86_64 port was written by Nicholas J. Kain and is licensed under\n" +
	"the standard MIT terms.\n" +
	"\n" +
	"The mips and microblaze ports were originally written by Richard\n" +
	"Pennington for use in the ellcc project. The original code was adapted\n" +
	"by Rich Felker for build system and code conventions during upstream\n" +
	"integration. It is licensed under the standard MIT terms.\n" +
	"\n" +
	"The mips64 port was contributed by Imagination Technologies and is\n" +
	"licensed under the standard MIT terms.\n" +
	"\n" +
	"The powerpc port was also originally written by Richard Pennington,\n" +
	"and later supplemented and integrated by John Spencer. It is licensed\n" +
	"under the standard MIT terms.\n" +
	"\n" +
	"All other files which have no copyright comments are original works\n" +
	"produced specifically for use as part of this library, written either\n" +
	"by Rich Felker, the main author of the library, or by one or more\n" +
	"contibutors listed above. Details on authorship of individual files\n" +
	"can be found in the git version control history of the project. The\n" +
	"omission of copyright and license comments in each file is in the\n" +
	"interest of source tree size.\n" +
	"\n" +
	"In addition, permission is hereby granted for all public header files\n" +
	"(include/* and arch/*/bits/*) and crt files intended to be linked into\n" +
	"applications (crt/*, ldso/dlstart.c, and arch/*/crt_arch.h) to omit\n" +
	"the copyright notice and permission notice otherwise required by the\n" +
	"license, and to use these files without any requirement of\n" +
	"attribution. These files include substantial contributions from:\n" +
	"\n" +
	"Bobby Bingham\n" +
	"John Spencer\n" +
	"Nicholas J. Kain\n" +
	"Rich Felker\n" +
	"Richard Pennington\n" +
	"Stefan Kristiansson\n" +
	"Szabolcs Nagy\n" +
	"\n" +
	"all of whom have explicitly granted such permission.\n" +
	"\n" +
	"This file previously contained text expressing a belief that most of\n" +
	"the files covered by the above exception were sufficiently trivial not\n" +
	"to be subject to copyright, resulting in confusion over whether it\n" +
	"negated the permissions granted in the license. In the spirit of\n" +
	"permissive licensing, and of not having licensing issues being an\n" +
	"obstacle to adoption, that text has been removed.\n" +
	"\n" +
	"----\n" +
	"\n" +
	"## go-netdb\n" +
	"\n" +
	"* **URL:** https://github.com/dominikh/go-netdb\n" +
	"\n" +
	"----\n" +
	"\n" +
	"Copyright (c) 2012 Dominik Honnef\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of this software and associated documentation files (the\n" +
	"\"Software\"), to deal in the Software without restriction, including\n" +
	"without limitation the rights to use, copy, modify, merge, publish,\n" +
	"distribute, sublicense, and/or sell copies of the Software, and to\n" +
	"permit persons to whom the Software is furnished to do so, subject to\n" +
	"the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be\n" +
	"included in all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.\n" +
	"IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY\n" +
	"CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT,\n" +
	"TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE\n" +
	"SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.\n" +
	"\n" +
	"----\n" +
	"\n" +
	"## NixOS/nixpkgs\n" +
	"\n" +
	"* **URL:** https://github.com/NixOS/nixpkgs\n" +
	"\n" +
	"----\n" +
	"\n" +
	"Copyright (c) 2003-2025 Eelco Dolstra and the Nixpkgs/NixOS contributors\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of this software and associated documentation files (the\n" +
	"\"Software\"), to deal in the Software without restriction, including\n" +
	"without limitation the rights to use, copy, modify, merge, publish,\n" +
	"distribute, sublicense, and/or sell copies of the Software, and to\n" +
	"permit persons to whom the Software is furnished to do so, subject to\n" +
	"the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be\n" +
	"included in all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND\n" +
	"NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE\n" +
	"LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION\n" +
	"OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION\n" +
	"WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### modernc.org/mathutil v1.7.1\n" +
	"\n" +
	"Source: https://gitlab.com/cznic/mathutil  \n" +
	"Licence: BSD-3-Clause\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2014 The mathutil Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the names of the authors nor the names of the\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"### modernc.org/memory v1.12.1\n" +
	"\n" +
	"Source: https://gitlab.com/cznic/memory  \n" +
	"Licence: BSD-3-Clause (bundled Go and mmap-go notices included)\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2017 The Memory Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the names of the authors nor the names of the\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"**LICENSE-GO**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google Inc. nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"**LICENSE-MMAP-GO**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2011, Evan Shaw <edsrzf@gmail.com>\n" +
	"All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are met:\n" +
	"    * Redistributions of source code must retain the above copyright\n" +
	"      notice, this list of conditions and the following disclaimer.\n" +
	"    * Redistributions in binary form must reproduce the above copyright\n" +
	"      notice, this list of conditions and the following disclaimer in the\n" +
	"      documentation and/or other materials provided with the distribution.\n" +
	"    * Neither the name of the copyright holder nor the\n" +
	"      names of its contributors may be used to endorse or promote products\n" +
	"      derived from this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS \"AS IS\" AND\n" +
	"ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED\n" +
	"WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE\n" +
	"DISCLAIMED. IN NO EVENT SHALL <COPYRIGHT HOLDER> BE LIABLE FOR ANY\n" +
	"DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES\n" +
	"(INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES;\n" +
	"LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND\n" +
	"ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS\n" +
	"SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"### modernc.org/sqlite v1.61.0\n" +
	"\n" +
	"Source: https://gitlab.com/cznic/sqlite  \n" +
	"Licence: BSD-3-Clause (SQLite public domain; bundled third-party notices included)\n" +
	"\n" +
	"**LICENSE**\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2017 The Sqlite Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are met:\n" +
	"\n" +
	"1. Redistributions of source code must retain the above copyright notice, this\n" +
	"list of conditions and the following disclaimer.\n" +
	"\n" +
	"2. Redistributions in binary form must reproduce the above copyright notice,\n" +
	"this list of conditions and the following disclaimer in the documentation\n" +
	"and/or other materials provided with the distribution.\n" +
	"\n" +
	"3. Neither the name of the copyright holder nor the names of its contributors\n" +
	"may be used to endorse or promote products derived from this software without\n" +
	"specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS \"AS IS\" AND\n" +
	"ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED\n" +
	"WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE\n" +
	"DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE\n" +
	"FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL\n" +
	"DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR\n" +
	"SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER\n" +
	"CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,\n" +
	"OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"**LICENSE-SQLITE**\n" +
	"\n" +
	"```text\n" +
	"SQLite Is Public Domain\n" +
	"\n" +
	"All of the code and documentation in SQLite has been dedicated to the public\n" +
	"domain by the authors. All code authors, and representatives of the companies\n" +
	"they work for, have signed affidavits dedicating their contributions to the\n" +
	"public domain and originals of those signed affidavits are stored in a firesafe\n" +
	"at the main offices of Hwaci. Anyone is free to copy, modify, publish, use,\n" +
	"compile, sell, or distribute the original SQLite code, either in source code\n" +
	"form or as a compiled binary, for any purpose, commercial or non-commercial,\n" +
	"and by any means.\n" +
	"\n" +
	"The previous paragraph applies to the deliverable code and documentation in\n" +
	"SQLite - those parts of the SQLite library that you actually bundle and ship\n" +
	"with a larger application. Some scripts used as part of the build process (for\n" +
	"example the \"configure\" scripts generated by autoconf) might fall under other\n" +
	"open-source licenses. Nothing from these build scripts ever reaches the final\n" +
	"deliverable SQLite library, however, and so the licenses associated with those\n" +
	"scripts should not be a factor in assessing your rights to copy and use the\n" +
	"SQLite library.\n" +
	"\n" +
	"All of the deliverable code in SQLite has been written from scratch. No code\n" +
	"has been taken from other projects or from the open internet. Every line of\n" +
	"code can be traced back to its original author, and all of those authors have\n" +
	"public domain dedications on file. So the SQLite code base is clean and is\n" +
	"uncontaminated with licensed code from other projects.\n" +
	"```\n" +
	"**LICENSE-SQLITE_VEC**\n" +
	"\n" +
	"```text\n" +
	"MIT License\n" +
	"\n" +
	"Copyright (c) 2024 Alex Garcia\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"**LICENSE-3RD-PARTY.md**\n" +
	"\n" +
	"```text\n" +
	"# Third-Party Licenses\n" +
	"\n" +
	"`modernc.org/sqlite` is BSD-3-Clause; that license is in [LICENSE](LICENSE) and it is\n" +
	"not repeated here. This file accounts for everything else -- every other body of code,\n" +
	"of any origin, that reaches you through this repository.\n" +
	"\n" +
	"The list is **transitively flattened**. It is not the direct dependencies of\n" +
	"`go.mod`: it is the whole module graph, `go list -m all`, plus the third-party C that\n" +
	"was transpiled into Go and committed here, plus the upstream notices that dependencies\n" +
	"carry in turn -- musl libc, for one, reaches you through `modernc.org/libc` and appears\n" +
	"below on its own account. Each component is classified by what it actually does to a\n" +
	"program that imports this driver, because \"a dependency\" and \"code in your binary\"\n" +
	"are not the same question:\n" +
	"\n" +
	"- [1. Components linked into your program](#1-components-linked-into-your-program)\n" +
	"- [2. Components used only by the test suite](#2-components-used-only-by-the-test-suite)\n" +
	"- [3. Components in the module graph, not compiled into anything](#3-components-in-the-module-graph-not-compiled-into-anything)\n" +
	"- [4. Third-party material in the repository, outside any build](#4-third-party-material-in-the-repository-outside-any-build)\n" +
	"- [Appendix A: license texts](#appendix-a-license-texts)\n" +
	"- [Appendix B: inherited third-party notices](#appendix-b-inherited-third-party-notices)\n" +
	"\n" +
	"Every license text referenced by the tables is reproduced in full in Appendix A. Where\n" +
	"several components share one text, it appears once, with every copyright notice that\n" +
	"came with it merged in place -- nothing is summarized, truncated or linked away.\n" +
	"\n" +
	"<!--\n" +
	"Generated by licensegen. Do not edit by hand: run `make licenses`.\n" +
	"The output is deterministic and carries no timestamp, so a diff here means the tree's\n" +
	"third-party content really changed.\n" +
	"-->\n" +
	"\n" +
	"## 1. Components linked into your program\n" +
	"\n" +
	"Everything below ends up in a binary that imports `modernc.org/sqlite`. This is the\n" +
	"section that matters when you redistribute software built on this driver: the notices\n" +
	"and license texts it points at are the ones you have to carry with you.\n" +
	"\n" +
	"| Component | Version | License | Reached via | Text |\n" +
	"| --- | --- | --- | --- | --- |\n" +
	"| [github.com/dustin/go-humanize](https://pkg.go.dev/github.com/dustin/go-humanize) | v1.1.0 | MIT | modernc.org/libc, `go.mod` | [L1](#L1) |\n" +
	"| [github.com/google/uuid](https://pkg.go.dev/github.com/google/uuid) | v1.6.0 | BSD-3-Clause | modernc.org/libc, `go.mod` | [L2](#L2) |\n" +
	"| [github.com/remyoudompheng/bigfft](https://pkg.go.dev/github.com/remyoudompheng/bigfft) | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | modernc.org/fileutil, modernc.org/libc, modernc.org/mathutil, modernc.org/memory, `go.mod` | [L2](#L2) |\n" +
	"| [Go](https://github.com/golang/go) | -- | BSD-3-Clause | modernc.org/libc | [N1](#N1) |\n" +
	"| [go-netdb](https://github.com/dominikh/go-netdb) | -- | MIT | modernc.org/libc | [N1](#N1) |\n" +
	"| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) | v0.49.0 | BSD-3-Clause | github.com/google/pprof, github.com/mattn/go-isatty, modernc.org/libc, modernc.org/memory, `go.mod` | [L3](#L3) |\n" +
	"| [modernc.org/libc](https://pkg.go.dev/modernc.org/libc) | v1.79.0 | BSD-3-Clause | `go.mod` | [L4](#L4) |\n" +
	"| [modernc.org/mathutil](https://pkg.go.dev/modernc.org/mathutil) | v1.7.1 | BSD-3-Clause | modernc.org/fileutil, modernc.org/libc, modernc.org/memory, `go.mod` | [L4](#L4) |\n" +
	"| [modernc.org/memory](https://pkg.go.dev/modernc.org/memory) | v1.12.1 | BSD-3-Clause, attribution reference | modernc.org/libc, `go.mod` | [L4](#L4), [L2](#L2), [L5](#L5), [L6](#L6) |\n" +
	"| [musl libc](https://musl.libc.org/) | -- | MIT | modernc.org/libc | [N1](#N1) |\n" +
	"| [NixOS/nixpkgs](https://github.com/NixOS/nixpkgs) | -- | MIT | modernc.org/libc | [N1](#N1) |\n" +
	"| [SQLite](https://sqlite.org/) | 3.54.1 | public domain | transpiled into `lib/` | [L7](#L7) |\n" +
	"| [sqlite-vec](https://github.com/asg017/sqlite-vec) | v0.1.9 | MIT | transpiled into `vec/` | [L8](#L8) |\n" +
	"| [SQLite `test_demovfs.c`](https://www.sqlite.org/src/doc/trunk/src/test_demovfs.c) | -- | public domain | `vfs/c/vfs.c`, transpiled into `vfs/` | [L7](#L7) |\n" +
	"\n" +
	"- **SQLite** -- The SQLite C amalgamation, translated to Go by `modernc.org/ccgo`. Local copy of the upstream dedication: `LICENSE-SQLITE`.\n" +
	"- **sqlite-vec** -- Vector-search extension, linked only when `modernc.org/sqlite/vec` is imported. Local copy: `LICENSE-SQLITE_VEC`.\n" +
	"- **SQLite `test_demovfs.c`** -- Starting point of the Go-fs VFS bridge, linked only when `modernc.org/sqlite/vfs` is imported. Carries SQLite's own copyright disclaimer.\n" +
	"\n" +
	"## 2. Components used only by the test suite\n" +
	"\n" +
	"Compiled into this repository's own tests only. It is not part of the library and does\n" +
	"not reach a program that imports `modernc.org/sqlite`.\n" +
	"\n" +
	"| Component | Version | License | Reached via | Text |\n" +
	"| --- | --- | --- | --- | --- |\n" +
	"| [github.com/google/pprof](https://pkg.go.dev/github.com/google/pprof) | v0.0.0-20261016150608-1facf8f91b50 | Apache-2.0, BSD-3-Clause | `go.mod` | [L9](#L9), [L10](#L10) |\n" +
	"| [modernc.org/fileutil](https://pkg.go.dev/modernc.org/fileutil) | v1.4.0 | BSD-3-Clause | modernc.org/libc, `go.mod` | [L4](#L4), [L11](#L11) |\n" +
	"\n" +
	"## 3. Components in the module graph, not compiled into anything\n" +
	"\n" +
	"Reachable in the module graph -- `go list -m all` reports them, and the Go module proxy\n" +
	"will fetch them -- but no package of theirs is compiled into the library or into its\n" +
	"tests. They are listed for completeness, because tools that read `go.sum` or an SBOM\n" +
	"generated from the module graph will report them. Note in particular that the only\n" +
	"copyleft-adjacent license anywhere in this project, MPL-2.0, appears here and only here.\n" +
	"`modernc.org/ccgo` and `modernc.org/cc` are in this section because `modernc.org/libc`\n" +
	"requires them; they are separately the transpilers that produced the Go code in `lib/`\n" +
	"and `vec/`, but that happens in the sibling `libsqlite3` repository, not in any build of\n" +
	"this one.\n" +
	"\n" +
	"| Component | Version | License | Reached via | Text |\n" +
	"| --- | --- | --- | --- | --- |\n" +
	"| [github.com/chzyer/readline](https://pkg.go.dev/github.com/chzyer/readline) | v1.5.1 | MIT | github.com/google/pprof | [L12](#L12) |\n" +
	"| [github.com/hashicorp/golang-lru/v2](https://pkg.go.dev/github.com/hashicorp/golang-lru/v2) | v2.0.7 | MPL-2.0, BSD-3-Clause | modernc.org/libc | [L13](#L13), [L14](#L14) |\n" +
	"| [github.com/ianlancetaylor/demangle](https://pkg.go.dev/github.com/ianlancetaylor/demangle) | v0.0.0-20250417193237-f615e6bd150b | BSD-3-Clause | github.com/google/pprof | [L2](#L2) |\n" +
	"| [github.com/mattn/go-isatty](https://pkg.go.dev/github.com/mattn/go-isatty) | v0.0.24 | MIT | modernc.org/libc, `go.mod` | [L15](#L15) |\n" +
	"| [github.com/ncruces/go-strftime](https://pkg.go.dev/github.com/ncruces/go-strftime) | v1.1.0 | MIT | modernc.org/libc, `go.mod` | [L8](#L8) |\n" +
	"| [golang.org/x/mod](https://pkg.go.dev/golang.org/x/mod) | v0.42.0 | BSD-3-Clause | modernc.org/libc | [L3](#L3) |\n" +
	"| [golang.org/x/sync](https://pkg.go.dev/golang.org/x/sync) | v0.24.0 | BSD-3-Clause | modernc.org/libc | [L3](#L3) |\n" +
	"| [golang.org/x/tools](https://pkg.go.dev/golang.org/x/tools) | v0.52.0 | BSD-3-Clause | modernc.org/libc | [L3](#L3) |\n" +
	"| [modernc.org/cc/v4](https://pkg.go.dev/modernc.org/cc/v4) | v4.30.3 | BSD-3-Clause | modernc.org/libc | [L4](#L4) |\n" +
	"| [modernc.org/ccgo/v4](https://pkg.go.dev/modernc.org/ccgo/v4) | v4.37.0 | BSD-3-Clause | modernc.org/libc | [L4](#L4) |\n" +
	"| [modernc.org/gc/v2](https://pkg.go.dev/modernc.org/gc/v2) | v2.6.5 | BSD-3-Clause | modernc.org/libc | [L16](#L16) |\n" +
	"| [modernc.org/gc/v3](https://pkg.go.dev/modernc.org/gc/v3) | v3.2.0 | BSD-3-Clause | modernc.org/libc | [L16](#L16) |\n" +
	"| [modernc.org/goabi0](https://pkg.go.dev/modernc.org/goabi0) | v0.2.0 | BSD-3-Clause | modernc.org/libc | [L17](#L17) |\n" +
	"| [modernc.org/opt](https://pkg.go.dev/modernc.org/opt) | v0.2.0 | BSD-3-Clause | modernc.org/libc | [L4](#L4) |\n" +
	"| [modernc.org/sortutil](https://pkg.go.dev/modernc.org/sortutil) | v1.2.1 | BSD-3-Clause | modernc.org/libc | [L4](#L4) |\n" +
	"| [modernc.org/strutil](https://pkg.go.dev/modernc.org/strutil) | v1.2.1 | BSD-3-Clause | modernc.org/libc | [L4](#L4) |\n" +
	"| [modernc.org/token](https://pkg.go.dev/modernc.org/token) | v1.1.0 | BSD-3-Clause | modernc.org/libc | [L2](#L2) |\n" +
	"\n" +
	"## 4. Third-party material in the repository, outside any build\n" +
	"\n" +
	"Present in a clone or a source tarball of this repository, compiled into nothing. Listed\n" +
	"so that a redistribution of the source tree is covered as well as a redistribution of a\n" +
	"binary.\n" +
	"\n" +
	"| Material | Location | Origin | License | Text |\n" +
	"| --- | --- | --- | --- | --- |\n" +
	"| SQLite TCL test suite | `testdata/tcl/`, `testdata/overlay/`, `testdata/mptest.c` | [SQLite](https://sqlite.org/) | public domain | [L7](#L7) |\n" +
	"| Sponsor logos and word marks | `sponsors/` | the respective sponsors | -- | -- |\n" +
	"\n" +
	"The sponsor logos and word marks in `sponsors/` are the trademarks of their owners. They\n" +
	"are reproduced to acknowledge sponsorship, are not licensed under this project's\n" +
	"license, and confer no right to use those marks.\n" +
	"\n" +
	"`vendor_libs/` is a second, self-contained Go module holding the regeneration tool\n" +
	"invoked by `make vendor`. Its own dependencies are a subset of the modules already\n" +
	"listed above.\n" +
	"\n" +
	"## Appendix A: license texts\n" +
	"\n" +
	"Verbatim. The only editing is the merging of copyright notices where one text is shared\n" +
	"by several components; where a component's text is unique, it is byte-for-byte the file\n" +
	"shipped upstream.\n" +
	"\n" +
	"<a id=\"L1\"></a>\n" +
	"\n" +
	"### L1: MIT\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/dustin/go-humanize -- Copyright (c) 2005-2008  Dustin Sallings <dustin@spy.net>\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2005-2008  Dustin Sallings <dustin@spy.net>\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in\n" +
	"all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"\n" +
	"<http://www.opensource.org/licenses/mit-license.php>\n" +
	"```\n" +
	"\n" +
	"<a id=\"L2\"></a>\n" +
	"\n" +
	"### L2: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/google/uuid -- Copyright (c) 2009,2014 Google Inc. All rights reserved.\n" +
	"- github.com/ianlancetaylor/demangle -- Copyright (c) 2015 The Go Authors. All rights reserved.\n" +
	"- github.com/remyoudompheng/bigfft -- Copyright (c) 2012 The Go Authors. All rights reserved.\n" +
	"- modernc.org/memory (`LICENSE-GO`) -- Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"- modernc.org/token -- Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2009,2014 Google Inc. All rights reserved.\n" +
	"Copyright (c) 2015 The Go Authors. All rights reserved.\n" +
	"Copyright (c) 2012 The Go Authors. All rights reserved.\n" +
	"Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google Inc. nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L3\"></a>\n" +
	"\n" +
	"### L3: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- golang.org/x/mod -- Copyright 2009 The Go Authors.\n" +
	"- golang.org/x/sync -- Copyright 2009 The Go Authors.\n" +
	"- golang.org/x/sys -- Copyright 2009 The Go Authors.\n" +
	"- golang.org/x/tools -- Copyright 2009 The Go Authors.\n" +
	"\n" +
	"```text\n" +
	"Copyright 2009 The Go Authors.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google LLC nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L4\"></a>\n" +
	"\n" +
	"### L4: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- modernc.org/cc/v4 -- Copyright (c) 2014 The CC Authors. All rights reserved.\n" +
	"- modernc.org/ccgo/v4 -- Copyright (c) 2017 The CCGO Authors. All rights reserved.\n" +
	"- modernc.org/fileutil -- Copyright (c) 2014 The fileutil Authors. All rights reserved.\n" +
	"- modernc.org/libc -- Copyright (c) 2017 The Libc Authors. All rights reserved.\n" +
	"- modernc.org/mathutil -- Copyright (c) 2014 The mathutil Authors. All rights reserved.\n" +
	"- modernc.org/mathutil (`mersenne/LICENSE`) -- Copyright (c) 2014 The mersenne Authors. All rights reserved.\n" +
	"- modernc.org/memory -- Copyright (c) 2017 The Memory Authors. All rights reserved.\n" +
	"- modernc.org/opt -- Copyright (c) 2019 The Opt Authors. All rights reserved.\n" +
	"- modernc.org/sortutil -- Copyright (c) 2014 The sortutil Authors. All rights reserved.\n" +
	"- modernc.org/strutil -- Copyright (c) 2014 The strutil Authors. All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2014 The CC Authors. All rights reserved.\n" +
	"Copyright (c) 2017 The CCGO Authors. All rights reserved.\n" +
	"Copyright (c) 2014 The fileutil Authors. All rights reserved.\n" +
	"Copyright (c) 2017 The Libc Authors. All rights reserved.\n" +
	"Copyright (c) 2014 The mathutil Authors. All rights reserved.\n" +
	"Copyright (c) 2014 The mersenne Authors. All rights reserved.\n" +
	"Copyright (c) 2017 The Memory Authors. All rights reserved.\n" +
	"Copyright (c) 2019 The Opt Authors. All rights reserved.\n" +
	"Copyright (c) 2014 The sortutil Authors. All rights reserved.\n" +
	"Copyright (c) 2014 The strutil Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the names of the authors nor the names of the\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L5\"></a>\n" +
	"\n" +
	"### L5: attribution reference\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- modernc.org/memory (`LICENSE-LOGO`)\n" +
	"\n" +
	"```text\n" +
	"https://commons.wikimedia.org/wiki/File:Memory_infra_logo.png\n" +
	"```\n" +
	"\n" +
	"<a id=\"L6\"></a>\n" +
	"\n" +
	"### L6: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- modernc.org/memory (`LICENSE-MMAP-GO`) -- Copyright (c) 2011, Evan Shaw <edsrzf@gmail.com> All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2011, Evan Shaw <edsrzf@gmail.com>\n" +
	"All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are met:\n" +
	"    * Redistributions of source code must retain the above copyright\n" +
	"      notice, this list of conditions and the following disclaimer.\n" +
	"    * Redistributions in binary form must reproduce the above copyright\n" +
	"      notice, this list of conditions and the following disclaimer in the\n" +
	"      documentation and/or other materials provided with the distribution.\n" +
	"    * Neither the name of the copyright holder nor the\n" +
	"      names of its contributors may be used to endorse or promote products\n" +
	"      derived from this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS \"AS IS\" AND\n" +
	"ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED\n" +
	"WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE\n" +
	"DISCLAIMED. IN NO EVENT SHALL <COPYRIGHT HOLDER> BE LIABLE FOR ANY\n" +
	"DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES\n" +
	"(INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES;\n" +
	"LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND\n" +
	"ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS\n" +
	"SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L7\"></a>\n" +
	"\n" +
	"### L7: public domain\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- SQLite 3.54.1 (`LICENSE-SQLITE`)\n" +
	"- SQLite `test_demovfs.c`\n" +
	"- SQLite test suite (`testdata/`)\n" +
	"\n" +
	"```text\n" +
	"SQLite Is Public Domain\n" +
	"\n" +
	"All of the code and documentation in SQLite has been dedicated to the public\n" +
	"domain by the authors. All code authors, and representatives of the companies\n" +
	"they work for, have signed affidavits dedicating their contributions to the\n" +
	"public domain and originals of those signed affidavits are stored in a firesafe\n" +
	"at the main offices of Hwaci. Anyone is free to copy, modify, publish, use,\n" +
	"compile, sell, or distribute the original SQLite code, either in source code\n" +
	"form or as a compiled binary, for any purpose, commercial or non-commercial,\n" +
	"and by any means.\n" +
	"\n" +
	"The previous paragraph applies to the deliverable code and documentation in\n" +
	"SQLite - those parts of the SQLite library that you actually bundle and ship\n" +
	"with a larger application. Some scripts used as part of the build process (for\n" +
	"example the \"configure\" scripts generated by autoconf) might fall under other\n" +
	"open-source licenses. Nothing from these build scripts ever reaches the final\n" +
	"deliverable SQLite library, however, and so the licenses associated with those\n" +
	"scripts should not be a factor in assessing your rights to copy and use the\n" +
	"SQLite library.\n" +
	"\n" +
	"All of the deliverable code in SQLite has been written from scratch. No code\n" +
	"has been taken from other projects or from the open internet. Every line of\n" +
	"code can be traced back to its original author, and all of those authors have\n" +
	"public domain dedications on file. So the SQLite code base is clean and is\n" +
	"uncontaminated with licensed code from other projects.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L8\"></a>\n" +
	"\n" +
	"### L8: MIT\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/ncruces/go-strftime -- Copyright (c) 2022 Nuno Cruces\n" +
	"- sqlite-vec v0.1.9 (`LICENSE-SQLITE_VEC`) -- Copyright (c) 2024 Alex Garcia\n" +
	"\n" +
	"```text\n" +
	"MIT License\n" +
	"\n" +
	"Copyright (c) 2022 Nuno Cruces\n" +
	"Copyright (c) 2024 Alex Garcia\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L9\"></a>\n" +
	"\n" +
	"### L9: Apache-2.0\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/google/pprof --    Copyright [yyyy] [name of copyright owner]\n" +
	"\n" +
	"```text\n" +
	"                                 Apache License\n" +
	"                           Version 2.0, January 2004\n" +
	"                        http://www.apache.org/licenses/\n" +
	"\n" +
	"   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION\n" +
	"\n" +
	"   1. Definitions.\n" +
	"\n" +
	"      \"License\" shall mean the terms and conditions for use, reproduction,\n" +
	"      and distribution as defined by Sections 1 through 9 of this document.\n" +
	"\n" +
	"      \"Licensor\" shall mean the copyright owner or entity authorized by\n" +
	"      the copyright owner that is granting the License.\n" +
	"\n" +
	"      \"Legal Entity\" shall mean the union of the acting entity and all\n" +
	"      other entities that control, are controlled by, or are under common\n" +
	"      control with that entity. For the purposes of this definition,\n" +
	"      \"control\" means (i) the power, direct or indirect, to cause the\n" +
	"      direction or management of such entity, whether by contract or\n" +
	"      otherwise, or (ii) ownership of fifty percent (50%) or more of the\n" +
	"      outstanding shares, or (iii) beneficial ownership of such entity.\n" +
	"\n" +
	"      \"You\" (or \"Your\") shall mean an individual or Legal Entity\n" +
	"      exercising permissions granted by this License.\n" +
	"\n" +
	"      \"Source\" form shall mean the preferred form for making modifications,\n" +
	"      including but not limited to software source code, documentation\n" +
	"      source, and configuration files.\n" +
	"\n" +
	"      \"Object\" form shall mean any form resulting from mechanical\n" +
	"      transformation or translation of a Source form, including but\n" +
	"      not limited to compiled object code, generated documentation,\n" +
	"      and conversions to other media types.\n" +
	"\n" +
	"      \"Work\" shall mean the work of authorship, whether in Source or\n" +
	"      Object form, made available under the License, as indicated by a\n" +
	"      copyright notice that is included in or attached to the work\n" +
	"      (an example is provided in the Appendix below).\n" +
	"\n" +
	"      \"Derivative Works\" shall mean any work, whether in Source or Object\n" +
	"      form, that is based on (or derived from) the Work and for which the\n" +
	"      editorial revisions, annotations, elaborations, or other modifications\n" +
	"      represent, as a whole, an original work of authorship. For the purposes\n" +
	"      of this License, Derivative Works shall not include works that remain\n" +
	"      separable from, or merely link (or bind by name) to the interfaces of,\n" +
	"      the Work and Derivative Works thereof.\n" +
	"\n" +
	"      \"Contribution\" shall mean any work of authorship, including\n" +
	"      the original version of the Work and any modifications or additions\n" +
	"      to that Work or Derivative Works thereof, that is intentionally\n" +
	"      submitted to Licensor for inclusion in the Work by the copyright owner\n" +
	"      or by an individual or Legal Entity authorized to submit on behalf of\n" +
	"      the copyright owner. For the purposes of this definition, \"submitted\"\n" +
	"      means any form of electronic, verbal, or written communication sent\n" +
	"      to the Licensor or its representatives, including but not limited to\n" +
	"      communication on electronic mailing lists, source code control systems,\n" +
	"      and issue tracking systems that are managed by, or on behalf of, the\n" +
	"      Licensor for the purpose of discussing and improving the Work, but\n" +
	"      excluding communication that is conspicuously marked or otherwise\n" +
	"      designated in writing by the copyright owner as \"Not a Contribution.\"\n" +
	"\n" +
	"      \"Contributor\" shall mean Licensor and any individual or Legal Entity\n" +
	"      on behalf of whom a Contribution has been received by Licensor and\n" +
	"      subsequently incorporated within the Work.\n" +
	"\n" +
	"   2. Grant of Copyright License. Subject to the terms and conditions of\n" +
	"      this License, each Contributor hereby grants to You a perpetual,\n" +
	"      worldwide, non-exclusive, no-charge, royalty-free, irrevocable\n" +
	"      copyright license to reproduce, prepare Derivative Works of,\n" +
	"      publicly display, publicly perform, sublicense, and distribute the\n" +
	"      Work and such Derivative Works in Source or Object form.\n" +
	"\n" +
	"   3. Grant of Patent License. Subject to the terms and conditions of\n" +
	"      this License, each Contributor hereby grants to You a perpetual,\n" +
	"      worldwide, non-exclusive, no-charge, royalty-free, irrevocable\n" +
	"      (except as stated in this section) patent license to make, have made,\n" +
	"      use, offer to sell, sell, import, and otherwise transfer the Work,\n" +
	"      where such license applies only to those patent claims licensable\n" +
	"      by such Contributor that are necessarily infringed by their\n" +
	"      Contribution(s) alone or by combination of their Contribution(s)\n" +
	"      with the Work to which such Contribution(s) was submitted. If You\n" +
	"      institute patent litigation against any entity (including a\n" +
	"      cross-claim or counterclaim in a lawsuit) alleging that the Work\n" +
	"      or a Contribution incorporated within the Work constitutes direct\n" +
	"      or contributory patent infringement, then any patent licenses\n" +
	"      granted to You under this License for that Work shall terminate\n" +
	"      as of the date such litigation is filed.\n" +
	"\n" +
	"   4. Redistribution. You may reproduce and distribute copies of the\n" +
	"      Work or Derivative Works thereof in any medium, with or without\n" +
	"      modifications, and in Source or Object form, provided that You\n" +
	"      meet the following conditions:\n" +
	"\n" +
	"      (a) You must give any other recipients of the Work or\n" +
	"          Derivative Works a copy of this License; and\n" +
	"\n" +
	"      (b) You must cause any modified files to carry prominent notices\n" +
	"          stating that You changed the files; and\n" +
	"\n" +
	"      (c) You must retain, in the Source form of any Derivative Works\n" +
	"          that You distribute, all copyright, patent, trademark, and\n" +
	"          attribution notices from the Source form of the Work,\n" +
	"          excluding those notices that do not pertain to any part of\n" +
	"          the Derivative Works; and\n" +
	"\n" +
	"      (d) If the Work includes a \"NOTICE\" text file as part of its\n" +
	"          distribution, then any Derivative Works that You distribute must\n" +
	"          include a readable copy of the attribution notices contained\n" +
	"          within such NOTICE file, excluding those notices that do not\n" +
	"          pertain to any part of the Derivative Works, in at least one\n" +
	"          of the following places: within a NOTICE text file distributed\n" +
	"          as part of the Derivative Works; within the Source form or\n" +
	"          documentation, if provided along with the Derivative Works; or,\n" +
	"          within a display generated by the Derivative Works, if and\n" +
	"          wherever such third-party notices normally appear. The contents\n" +
	"          of the NOTICE file are for informational purposes only and\n" +
	"          do not modify the License. You may add Your own attribution\n" +
	"          notices within Derivative Works that You distribute, alongside\n" +
	"          or as an addendum to the NOTICE text from the Work, provided\n" +
	"          that such additional attribution notices cannot be construed\n" +
	"          as modifying the License.\n" +
	"\n" +
	"      You may add Your own copyright statement to Your modifications and\n" +
	"      may provide additional or different license terms and conditions\n" +
	"      for use, reproduction, or distribution of Your modifications, or\n" +
	"      for any such Derivative Works as a whole, provided Your use,\n" +
	"      reproduction, and distribution of the Work otherwise complies with\n" +
	"      the conditions stated in this License.\n" +
	"\n" +
	"   5. Submission of Contributions. Unless You explicitly state otherwise,\n" +
	"      any Contribution intentionally submitted for inclusion in the Work\n" +
	"      by You to the Licensor shall be under the terms and conditions of\n" +
	"      this License, without any additional terms or conditions.\n" +
	"      Notwithstanding the above, nothing herein shall supersede or modify\n" +
	"      the terms of any separate license agreement you may have executed\n" +
	"      with Licensor regarding such Contributions.\n" +
	"\n" +
	"   6. Trademarks. This License does not grant permission to use the trade\n" +
	"      names, trademarks, service marks, or product names of the Licensor,\n" +
	"      except as required for reasonable and customary use in describing the\n" +
	"      origin of the Work and reproducing the content of the NOTICE file.\n" +
	"\n" +
	"   7. Disclaimer of Warranty. Unless required by applicable law or\n" +
	"      agreed to in writing, Licensor provides the Work (and each\n" +
	"      Contributor provides its Contributions) on an \"AS IS\" BASIS,\n" +
	"      WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or\n" +
	"      implied, including, without limitation, any warranties or conditions\n" +
	"      of TITLE, NON-INFRINGEMENT, MERCHANTABILITY, or FITNESS FOR A\n" +
	"      PARTICULAR PURPOSE. You are solely responsible for determining the\n" +
	"      appropriateness of using or redistributing the Work and assume any\n" +
	"      risks associated with Your exercise of permissions under this License.\n" +
	"\n" +
	"   8. Limitation of Liability. In no event and under no legal theory,\n" +
	"      whether in tort (including negligence), contract, or otherwise,\n" +
	"      unless required by applicable law (such as deliberate and grossly\n" +
	"      negligent acts) or agreed to in writing, shall any Contributor be\n" +
	"      liable to You for damages, including any direct, indirect, special,\n" +
	"      incidental, or consequential damages of any character arising as a\n" +
	"      result of this License or out of the use or inability to use the\n" +
	"      Work (including but not limited to damages for loss of goodwill,\n" +
	"      work stoppage, computer failure or malfunction, or any and all\n" +
	"      other commercial damages or losses), even if such Contributor\n" +
	"      has been advised of the possibility of such damages.\n" +
	"\n" +
	"   9. Accepting Warranty or Additional Liability. While redistributing\n" +
	"      the Work or Derivative Works thereof, You may choose to offer,\n" +
	"      and charge a fee for, acceptance of support, warranty, indemnity,\n" +
	"      or other liability obligations and/or rights consistent with this\n" +
	"      License. However, in accepting such obligations, You may act only\n" +
	"      on Your own behalf and on Your sole responsibility, not on behalf\n" +
	"      of any other Contributor, and only if You agree to indemnify,\n" +
	"      defend, and hold each Contributor harmless for any liability\n" +
	"      incurred by, or claims asserted against, such Contributor by reason\n" +
	"      of your accepting any such warranty or additional liability.\n" +
	"\n" +
	"   END OF TERMS AND CONDITIONS\n" +
	"\n" +
	"   APPENDIX: How to apply the Apache License to your work.\n" +
	"\n" +
	"      To apply the Apache License to your work, attach the following\n" +
	"      boilerplate notice, with the fields enclosed by brackets \"[]\"\n" +
	"      replaced with your own identifying information. (Don't include\n" +
	"      the brackets!)  The text should be enclosed in the appropriate\n" +
	"      comment syntax for the file format. We also recommend that a\n" +
	"      file or class name and description of purpose be included on the\n" +
	"      same \"printed page\" as the copyright notice for easier\n" +
	"      identification within third-party archives.\n" +
	"\n" +
	"   Copyright [yyyy] [name of copyright owner]\n" +
	"\n" +
	"   Licensed under the Apache License, Version 2.0 (the \"License\");\n" +
	"   you may not use this file except in compliance with the License.\n" +
	"   You may obtain a copy of the License at\n" +
	"\n" +
	"       http://www.apache.org/licenses/LICENSE-2.0\n" +
	"\n" +
	"   Unless required by applicable law or agreed to in writing, software\n" +
	"   distributed under the License is distributed on an \"AS IS\" BASIS,\n" +
	"   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.\n" +
	"   See the License for the specific language governing permissions and\n" +
	"   limitations under the License.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L10\"></a>\n" +
	"\n" +
	"### L10: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/google/pprof (`third_party/svgpan/LICENSE`) -- Copyright 2009-2017 Andrea Leofreddi <a.leofreddi@vleo.net>. All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"Copyright 2009-2017 Andrea Leofreddi <a.leofreddi@vleo.net>. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without modification, are\n" +
	"permitted provided that the following conditions are met:\n" +
	"\n" +
	"   1. Redistributions of source code must retain the above copyright\n" +
	"      notice, this list of conditions and the following disclaimer.\n" +
	"   2. Redistributions in binary form must reproduce the above copyright\n" +
	"      notice, this list of conditions and the following disclaimer in the\n" +
	"      documentation and/or other materials provided with the distribution.\n" +
	"   3. Neither the name of the copyright holder nor the names of its\n" +
	"      contributors may be used to endorse or promote products derived from\n" +
	"      this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY COPYRIGHT HOLDERS AND CONTRIBUTORS ``AS IS'' AND ANY EXPRESS\n" +
	"OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY\n" +
	"AND FITNESS FOR A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL COPYRIGHT HOLDERS OR\n" +
	"CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR\n" +
	"CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR\n" +
	"SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON\n" +
	"ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING\n" +
	"NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF\n" +
	"ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"\n" +
	"The views and conclusions contained in the software and documentation are those of the\n" +
	"authors and should not be interpreted as representing official policies, either expressed\n" +
	"or implied, of Andrea Leofreddi.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L11\"></a>\n" +
	"\n" +
	"### L11: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- modernc.org/fileutil (`falloc/LICENSE`) -- Copyright (c) 2011 CZ.NIC z.s.p.o. All rights reserved.\n" +
	"- modernc.org/fileutil (`hdb/LICENSE`) -- Copyright (c) 2011 CZ.NIC z.s.p.o. All rights reserved.\n" +
	"- modernc.org/fileutil (`storage/LICENSE`) -- Copyright (c) 2011 CZ.NIC z.s.p.o. All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2011 CZ.NIC z.s.p.o. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of CZ.NIC nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L12\"></a>\n" +
	"\n" +
	"### L12: MIT\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/chzyer/readline -- Copyright (c) 2015 Chzyer\n" +
	"\n" +
	"```text\n" +
	"The MIT License (MIT)\n" +
	"\n" +
	"Copyright (c) 2015 Chzyer\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L13\"></a>\n" +
	"\n" +
	"### L13: MPL-2.0\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/hashicorp/golang-lru/v2 -- Copyright (c) 2014 HashiCorp, Inc.\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2014 HashiCorp, Inc.\n" +
	"\n" +
	"Mozilla Public License, version 2.0\n" +
	"\n" +
	"1. Definitions\n" +
	"\n" +
	"1.1. \"Contributor\"\n" +
	"\n" +
	"     means each individual or legal entity that creates, contributes to the\n" +
	"     creation of, or owns Covered Software.\n" +
	"\n" +
	"1.2. \"Contributor Version\"\n" +
	"\n" +
	"     means the combination of the Contributions of others (if any) used by a\n" +
	"     Contributor and that particular Contributor's Contribution.\n" +
	"\n" +
	"1.3. \"Contribution\"\n" +
	"\n" +
	"     means Covered Software of a particular Contributor.\n" +
	"\n" +
	"1.4. \"Covered Software\"\n" +
	"\n" +
	"     means Source Code Form to which the initial Contributor has attached the\n" +
	"     notice in Exhibit A, the Executable Form of such Source Code Form, and\n" +
	"     Modifications of such Source Code Form, in each case including portions\n" +
	"     thereof.\n" +
	"\n" +
	"1.5. \"Incompatible With Secondary Licenses\"\n" +
	"     means\n" +
	"\n" +
	"     a. that the initial Contributor has attached the notice described in\n" +
	"        Exhibit B to the Covered Software; or\n" +
	"\n" +
	"     b. that the Covered Software was made available under the terms of\n" +
	"        version 1.1 or earlier of the License, but not also under the terms of\n" +
	"        a Secondary License.\n" +
	"\n" +
	"1.6. \"Executable Form\"\n" +
	"\n" +
	"     means any form of the work other than Source Code Form.\n" +
	"\n" +
	"1.7. \"Larger Work\"\n" +
	"\n" +
	"     means a work that combines Covered Software with other material, in a\n" +
	"     separate file or files, that is not Covered Software.\n" +
	"\n" +
	"1.8. \"License\"\n" +
	"\n" +
	"     means this document.\n" +
	"\n" +
	"1.9. \"Licensable\"\n" +
	"\n" +
	"     means having the right to grant, to the maximum extent possible, whether\n" +
	"     at the time of the initial grant or subsequently, any and all of the\n" +
	"     rights conveyed by this License.\n" +
	"\n" +
	"1.10. \"Modifications\"\n" +
	"\n" +
	"     means any of the following:\n" +
	"\n" +
	"     a. any file in Source Code Form that results from an addition to,\n" +
	"        deletion from, or modification of the contents of Covered Software; or\n" +
	"\n" +
	"     b. any new file in Source Code Form that contains any Covered Software.\n" +
	"\n" +
	"1.11. \"Patent Claims\" of a Contributor\n" +
	"\n" +
	"      means any patent claim(s), including without limitation, method,\n" +
	"      process, and apparatus claims, in any patent Licensable by such\n" +
	"      Contributor that would be infringed, but for the grant of the License,\n" +
	"      by the making, using, selling, offering for sale, having made, import,\n" +
	"      or transfer of either its Contributions or its Contributor Version.\n" +
	"\n" +
	"1.12. \"Secondary License\"\n" +
	"\n" +
	"      means either the GNU General Public License, Version 2.0, the GNU Lesser\n" +
	"      General Public License, Version 2.1, the GNU Affero General Public\n" +
	"      License, Version 3.0, or any later versions of those licenses.\n" +
	"\n" +
	"1.13. \"Source Code Form\"\n" +
	"\n" +
	"      means the form of the work preferred for making modifications.\n" +
	"\n" +
	"1.14. \"You\" (or \"Your\")\n" +
	"\n" +
	"      means an individual or a legal entity exercising rights under this\n" +
	"      License. For legal entities, \"You\" includes any entity that controls, is\n" +
	"      controlled by, or is under common control with You. For purposes of this\n" +
	"      definition, \"control\" means (a) the power, direct or indirect, to cause\n" +
	"      the direction or management of such entity, whether by contract or\n" +
	"      otherwise, or (b) ownership of more than fifty percent (50%) of the\n" +
	"      outstanding shares or beneficial ownership of such entity.\n" +
	"\n" +
	"\n" +
	"2. License Grants and Conditions\n" +
	"\n" +
	"2.1. Grants\n" +
	"\n" +
	"     Each Contributor hereby grants You a world-wide, royalty-free,\n" +
	"     non-exclusive license:\n" +
	"\n" +
	"     a. under intellectual property rights (other than patent or trademark)\n" +
	"        Licensable by such Contributor to use, reproduce, make available,\n" +
	"        modify, display, perform, distribute, and otherwise exploit its\n" +
	"        Contributions, either on an unmodified basis, with Modifications, or\n" +
	"        as part of a Larger Work; and\n" +
	"\n" +
	"     b. under Patent Claims of such Contributor to make, use, sell, offer for\n" +
	"        sale, have made, import, and otherwise transfer either its\n" +
	"        Contributions or its Contributor Version.\n" +
	"\n" +
	"2.2. Effective Date\n" +
	"\n" +
	"     The licenses granted in Section 2.1 with respect to any Contribution\n" +
	"     become effective for each Contribution on the date the Contributor first\n" +
	"     distributes such Contribution.\n" +
	"\n" +
	"2.3. Limitations on Grant Scope\n" +
	"\n" +
	"     The licenses granted in this Section 2 are the only rights granted under\n" +
	"     this License. No additional rights or licenses will be implied from the\n" +
	"     distribution or licensing of Covered Software under this License.\n" +
	"     Notwithstanding Section 2.1(b) above, no patent license is granted by a\n" +
	"     Contributor:\n" +
	"\n" +
	"     a. for any code that a Contributor has removed from Covered Software; or\n" +
	"\n" +
	"     b. for infringements caused by: (i) Your and any other third party's\n" +
	"        modifications of Covered Software, or (ii) the combination of its\n" +
	"        Contributions with other software (except as part of its Contributor\n" +
	"        Version); or\n" +
	"\n" +
	"     c. under Patent Claims infringed by Covered Software in the absence of\n" +
	"        its Contributions.\n" +
	"\n" +
	"     This License does not grant any rights in the trademarks, service marks,\n" +
	"     or logos of any Contributor (except as may be necessary to comply with\n" +
	"     the notice requirements in Section 3.4).\n" +
	"\n" +
	"2.4. Subsequent Licenses\n" +
	"\n" +
	"     No Contributor makes additional grants as a result of Your choice to\n" +
	"     distribute the Covered Software under a subsequent version of this\n" +
	"     License (see Section 10.2) or under the terms of a Secondary License (if\n" +
	"     permitted under the terms of Section 3.3).\n" +
	"\n" +
	"2.5. Representation\n" +
	"\n" +
	"     Each Contributor represents that the Contributor believes its\n" +
	"     Contributions are its original creation(s) or it has sufficient rights to\n" +
	"     grant the rights to its Contributions conveyed by this License.\n" +
	"\n" +
	"2.6. Fair Use\n" +
	"\n" +
	"     This License is not intended to limit any rights You have under\n" +
	"     applicable copyright doctrines of fair use, fair dealing, or other\n" +
	"     equivalents.\n" +
	"\n" +
	"2.7. Conditions\n" +
	"\n" +
	"     Sections 3.1, 3.2, 3.3, and 3.4 are conditions of the licenses granted in\n" +
	"     Section 2.1.\n" +
	"\n" +
	"\n" +
	"3. Responsibilities\n" +
	"\n" +
	"3.1. Distribution of Source Form\n" +
	"\n" +
	"     All distribution of Covered Software in Source Code Form, including any\n" +
	"     Modifications that You create or to which You contribute, must be under\n" +
	"     the terms of this License. You must inform recipients that the Source\n" +
	"     Code Form of the Covered Software is governed by the terms of this\n" +
	"     License, and how they can obtain a copy of this License. You may not\n" +
	"     attempt to alter or restrict the recipients' rights in the Source Code\n" +
	"     Form.\n" +
	"\n" +
	"3.2. Distribution of Executable Form\n" +
	"\n" +
	"     If You distribute Covered Software in Executable Form then:\n" +
	"\n" +
	"     a. such Covered Software must also be made available in Source Code Form,\n" +
	"        as described in Section 3.1, and You must inform recipients of the\n" +
	"        Executable Form how they can obtain a copy of such Source Code Form by\n" +
	"        reasonable means in a timely manner, at a charge no more than the cost\n" +
	"        of distribution to the recipient; and\n" +
	"\n" +
	"     b. You may distribute such Executable Form under the terms of this\n" +
	"        License, or sublicense it under different terms, provided that the\n" +
	"        license for the Executable Form does not attempt to limit or alter the\n" +
	"        recipients' rights in the Source Code Form under this License.\n" +
	"\n" +
	"3.3. Distribution of a Larger Work\n" +
	"\n" +
	"     You may create and distribute a Larger Work under terms of Your choice,\n" +
	"     provided that You also comply with the requirements of this License for\n" +
	"     the Covered Software. If the Larger Work is a combination of Covered\n" +
	"     Software with a work governed by one or more Secondary Licenses, and the\n" +
	"     Covered Software is not Incompatible With Secondary Licenses, this\n" +
	"     License permits You to additionally distribute such Covered Software\n" +
	"     under the terms of such Secondary License(s), so that the recipient of\n" +
	"     the Larger Work may, at their option, further distribute the Covered\n" +
	"     Software under the terms of either this License or such Secondary\n" +
	"     License(s).\n" +
	"\n" +
	"3.4. Notices\n" +
	"\n" +
	"     You may not remove or alter the substance of any license notices\n" +
	"     (including copyright notices, patent notices, disclaimers of warranty, or\n" +
	"     limitations of liability) contained within the Source Code Form of the\n" +
	"     Covered Software, except that You may alter any license notices to the\n" +
	"     extent required to remedy known factual inaccuracies.\n" +
	"\n" +
	"3.5. Application of Additional Terms\n" +
	"\n" +
	"     You may choose to offer, and to charge a fee for, warranty, support,\n" +
	"     indemnity or liability obligations to one or more recipients of Covered\n" +
	"     Software. However, You may do so only on Your own behalf, and not on\n" +
	"     behalf of any Contributor. You must make it absolutely clear that any\n" +
	"     such warranty, support, indemnity, or liability obligation is offered by\n" +
	"     You alone, and You hereby agree to indemnify every Contributor for any\n" +
	"     liability incurred by such Contributor as a result of warranty, support,\n" +
	"     indemnity or liability terms You offer. You may include additional\n" +
	"     disclaimers of warranty and limitations of liability specific to any\n" +
	"     jurisdiction.\n" +
	"\n" +
	"4. Inability to Comply Due to Statute or Regulation\n" +
	"\n" +
	"   If it is impossible for You to comply with any of the terms of this License\n" +
	"   with respect to some or all of the Covered Software due to statute,\n" +
	"   judicial order, or regulation then You must: (a) comply with the terms of\n" +
	"   this License to the maximum extent possible; and (b) describe the\n" +
	"   limitations and the code they affect. Such description must be placed in a\n" +
	"   text file included with all distributions of the Covered Software under\n" +
	"   this License. Except to the extent prohibited by statute or regulation,\n" +
	"   such description must be sufficiently detailed for a recipient of ordinary\n" +
	"   skill to be able to understand it.\n" +
	"\n" +
	"5. Termination\n" +
	"\n" +
	"5.1. The rights granted under this License will terminate automatically if You\n" +
	"     fail to comply with any of its terms. However, if You become compliant,\n" +
	"     then the rights granted under this License from a particular Contributor\n" +
	"     are reinstated (a) provisionally, unless and until such Contributor\n" +
	"     explicitly and finally terminates Your grants, and (b) on an ongoing\n" +
	"     basis, if such Contributor fails to notify You of the non-compliance by\n" +
	"     some reasonable means prior to 60 days after You have come back into\n" +
	"     compliance. Moreover, Your grants from a particular Contributor are\n" +
	"     reinstated on an ongoing basis if such Contributor notifies You of the\n" +
	"     non-compliance by some reasonable means, this is the first time You have\n" +
	"     received notice of non-compliance with this License from such\n" +
	"     Contributor, and You become compliant prior to 30 days after Your receipt\n" +
	"     of the notice.\n" +
	"\n" +
	"5.2. If You initiate litigation against any entity by asserting a patent\n" +
	"     infringement claim (excluding declaratory judgment actions,\n" +
	"     counter-claims, and cross-claims) alleging that a Contributor Version\n" +
	"     directly or indirectly infringes any patent, then the rights granted to\n" +
	"     You by any and all Contributors for the Covered Software under Section\n" +
	"     2.1 of this License shall terminate.\n" +
	"\n" +
	"5.3. In the event of termination under Sections 5.1 or 5.2 above, all end user\n" +
	"     license agreements (excluding distributors and resellers) which have been\n" +
	"     validly granted by You or Your distributors under this License prior to\n" +
	"     termination shall survive termination.\n" +
	"\n" +
	"6. Disclaimer of Warranty\n" +
	"\n" +
	"   Covered Software is provided under this License on an \"as is\" basis,\n" +
	"   without warranty of any kind, either expressed, implied, or statutory,\n" +
	"   including, without limitation, warranties that the Covered Software is free\n" +
	"   of defects, merchantable, fit for a particular purpose or non-infringing.\n" +
	"   The entire risk as to the quality and performance of the Covered Software\n" +
	"   is with You. Should any Covered Software prove defective in any respect,\n" +
	"   You (not any Contributor) assume the cost of any necessary servicing,\n" +
	"   repair, or correction. This disclaimer of warranty constitutes an essential\n" +
	"   part of this License. No use of  any Covered Software is authorized under\n" +
	"   this License except under this disclaimer.\n" +
	"\n" +
	"7. Limitation of Liability\n" +
	"\n" +
	"   Under no circumstances and under no legal theory, whether tort (including\n" +
	"   negligence), contract, or otherwise, shall any Contributor, or anyone who\n" +
	"   distributes Covered Software as permitted above, be liable to You for any\n" +
	"   direct, indirect, special, incidental, or consequential damages of any\n" +
	"   character including, without limitation, damages for lost profits, loss of\n" +
	"   goodwill, work stoppage, computer failure or malfunction, or any and all\n" +
	"   other commercial damages or losses, even if such party shall have been\n" +
	"   informed of the possibility of such damages. This limitation of liability\n" +
	"   shall not apply to liability for death or personal injury resulting from\n" +
	"   such party's negligence to the extent applicable law prohibits such\n" +
	"   limitation. Some jurisdictions do not allow the exclusion or limitation of\n" +
	"   incidental or consequential damages, so this exclusion and limitation may\n" +
	"   not apply to You.\n" +
	"\n" +
	"8. Litigation\n" +
	"\n" +
	"   Any litigation relating to this License may be brought only in the courts\n" +
	"   of a jurisdiction where the defendant maintains its principal place of\n" +
	"   business and such litigation shall be governed by laws of that\n" +
	"   jurisdiction, without reference to its conflict-of-law provisions. Nothing\n" +
	"   in this Section shall prevent a party's ability to bring cross-claims or\n" +
	"   counter-claims.\n" +
	"\n" +
	"9. Miscellaneous\n" +
	"\n" +
	"   This License represents the complete agreement concerning the subject\n" +
	"   matter hereof. If any provision of this License is held to be\n" +
	"   unenforceable, such provision shall be reformed only to the extent\n" +
	"   necessary to make it enforceable. Any law or regulation which provides that\n" +
	"   the language of a contract shall be construed against the drafter shall not\n" +
	"   be used to construe this License against a Contributor.\n" +
	"\n" +
	"\n" +
	"10. Versions of the License\n" +
	"\n" +
	"10.1. New Versions\n" +
	"\n" +
	"      Mozilla Foundation is the license steward. Except as provided in Section\n" +
	"      10.3, no one other than the license steward has the right to modify or\n" +
	"      publish new versions of this License. Each version will be given a\n" +
	"      distinguishing version number.\n" +
	"\n" +
	"10.2. Effect of New Versions\n" +
	"\n" +
	"      You may distribute the Covered Software under the terms of the version\n" +
	"      of the License under which You originally received the Covered Software,\n" +
	"      or under the terms of any subsequent version published by the license\n" +
	"      steward.\n" +
	"\n" +
	"10.3. Modified Versions\n" +
	"\n" +
	"      If you create software not governed by this License, and you want to\n" +
	"      create a new license for such software, you may create and use a\n" +
	"      modified version of this License if you rename the license and remove\n" +
	"      any references to the name of the license steward (except to note that\n" +
	"      such modified license differs from this License).\n" +
	"\n" +
	"10.4. Distributing Source Code Form that is Incompatible With Secondary\n" +
	"      Licenses If You choose to distribute Source Code Form that is\n" +
	"      Incompatible With Secondary Licenses under the terms of this version of\n" +
	"      the License, the notice described in Exhibit B of this License must be\n" +
	"      attached.\n" +
	"\n" +
	"Exhibit A - Source Code Form License Notice\n" +
	"\n" +
	"      This Source Code Form is subject to the\n" +
	"      terms of the Mozilla Public License, v.\n" +
	"      2.0. If a copy of the MPL was not\n" +
	"      distributed with this file, You can\n" +
	"      obtain one at\n" +
	"      http://mozilla.org/MPL/2.0/.\n" +
	"\n" +
	"If it is not possible or desirable to put the notice in a particular file,\n" +
	"then You may include the notice in a location (such as a LICENSE file in a\n" +
	"relevant directory) where a recipient would be likely to look for such a\n" +
	"notice.\n" +
	"\n" +
	"You may add additional accurate notices of copyright ownership.\n" +
	"\n" +
	"Exhibit B - \"Incompatible With Secondary Licenses\" Notice\n" +
	"\n" +
	"      This Source Code Form is \"Incompatible\n" +
	"      With Secondary Licenses\", as defined by\n" +
	"      the Mozilla Public License, v. 2.0.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L14\"></a>\n" +
	"\n" +
	"### L14: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/hashicorp/golang-lru/v2 (`simplelru/LICENSE_list`) -- Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"This license applies to simplelru/list.go\n" +
	"\n" +
	"Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google Inc. nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L15\"></a>\n" +
	"\n" +
	"### L15: MIT\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- github.com/mattn/go-isatty -- Copyright (c) Yasuhiro MATSUMOTO <mattn.jp@gmail.com>\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) Yasuhiro MATSUMOTO <mattn.jp@gmail.com>\n" +
	"\n" +
	"MIT License (Expat)\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation files (the \"Software\"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"<a id=\"L16\"></a>\n" +
	"\n" +
	"### L16: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- modernc.org/gc/v2 -- Copyright (c) 2016 The GC Authors. All rights reserved.\n" +
	"- modernc.org/gc/v3 -- Copyright (c) 2016 The GC Authors. All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"-------------------------------------------------------------------------------\n" +
	"Copyright (c) 2016 The GC Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the names of the authors nor the names of the\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"-------------------------------------------------------------------------------\n" +
	"\n" +
	"Code in this repository contains or may contain\n" +
	"\n" +
	"\t- copied original code from\n" +
	"\t- code based on original code from\n" +
	"\t- code inspired by original code in\n" +
	"\n" +
	"    \"The Go Programming Language\" project at https://go.googlesource.com/go/.\n" +
	"\n" +
	"Copy of the license of the original code follows below\n" +
	"\n" +
	"-------------------------------------------------------------------------------\n" +
	"Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google Inc. nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"-------------------------------------------------------------------------------\n" +
	"```\n" +
	"\n" +
	"<a id=\"L17\"></a>\n" +
	"\n" +
	"### L17: BSD-3-Clause\n" +
	"\n" +
	"Applies to:\n" +
	"\n" +
	"- modernc.org/goabi0 -- Copyright (c) 2025 The goabi0 Authors. All rights reserved.\n" +
	"\n" +
	"```text\n" +
	"Copyright (c) 2025 The goabi0 Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are met:\n" +
	"\n" +
	"1. Redistributions of source code must retain the above copyright notice, this\n" +
	"list of conditions and the following disclaimer.\n" +
	"\n" +
	"2. Redistributions in binary form must reproduce the above copyright notice,\n" +
	"this list of conditions and the following disclaimer in the documentation\n" +
	"and/or other materials provided with the distribution.\n" +
	"\n" +
	"3. Neither the name of the copyright holder nor the names of its contributors\n" +
	"may be used to endorse or promote products derived from this software without\n" +
	"specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS \"AS IS\" AND\n" +
	"ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED\n" +
	"WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE\n" +
	"DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE\n" +
	"FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL\n" +
	"DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR\n" +
	"SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER\n" +
	"CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,\n" +
	"OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"```\n" +
	"\n" +
	"## Appendix B: inherited third-party notices\n" +
	"\n" +
	"These documents are the transitive tail: notices that a dependency carries for code of\n" +
	"its own that came from somewhere else. They are reproduced verbatim, with only the\n" +
	"Markdown heading levels shifted so they nest inside this file.\n" +
	"\n" +
	"<a id=\"N1\"></a>\n" +
	"\n" +
	"### N1: `LICENSE-3RD-PARTY.md` from modernc.org/libc\n" +
	"\n" +
	"Covers: Go (BSD-3-Clause), musl libc (MIT), go-netdb (MIT), NixOS/nixpkgs (MIT).\n" +
	"\n" +
	"---\n" +
	"\n" +
	"#### Third-Party Software Notices\n" +
	"\n" +
	"This repository contains code and assets acquired from third-party sources.\n" +
	"While the main project is licensed under the BSD-3 License, the components\n" +
	"listed below are subject to their own specific license terms and copyright\n" +
	"notices.\n" +
	"\n" +
	"The following is a list of third-party software included in this repository,\n" +
	"their locations, and their respective licenses.\n" +
	"\n" +
	"\n" +
	"----\n" +
	"\n" +
	"##### Go\n" +
	"\n" +
	"* **URL:** https://github.com/golang/go\n" +
	"----\n" +
	"\n" +
	"Copyright (c) 2009 The Go Authors. All rights reserved.\n" +
	"\n" +
	"Redistribution and use in source and binary forms, with or without\n" +
	"modification, are permitted provided that the following conditions are\n" +
	"met:\n" +
	"\n" +
	"   * Redistributions of source code must retain the above copyright\n" +
	"notice, this list of conditions and the following disclaimer.\n" +
	"   * Redistributions in binary form must reproduce the above\n" +
	"copyright notice, this list of conditions and the following disclaimer\n" +
	"in the documentation and/or other materials provided with the\n" +
	"distribution.\n" +
	"   * Neither the name of Google Inc. nor the names of its\n" +
	"contributors may be used to endorse or promote products derived from\n" +
	"this software without specific prior written permission.\n" +
	"\n" +
	"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS\n" +
	"\"AS IS\" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT\n" +
	"LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR\n" +
	"A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT\n" +
	"OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,\n" +
	"SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT\n" +
	"LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,\n" +
	"DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY\n" +
	"THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT\n" +
	"(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE\n" +
	"OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.\n" +
	"\n" +
	"----\n" +
	"\n" +
	"##### musl libc\n" +
	"\n" +
	"* **URL:** https://musl.libc.org/\n" +
	"\n" +
	"----\n" +
	"\n" +
	"musl as a whole is licensed under the following standard MIT license:\n" +
	"\n" +
	"----------------------------------------------------------------------\n" +
	"Copyright \u00a9 2005-2020 Rich Felker, et al.\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of this software and associated documentation files (the\n" +
	"\"Software\"), to deal in the Software without restriction, including\n" +
	"without limitation the rights to use, copy, modify, merge, publish,\n" +
	"distribute, sublicense, and/or sell copies of the Software, and to\n" +
	"permit persons to whom the Software is furnished to do so, subject to\n" +
	"the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be\n" +
	"included in all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.\n" +
	"IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY\n" +
	"CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT,\n" +
	"TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE\n" +
	"SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.\n" +
	"----------------------------------------------------------------------\n" +
	"\n" +
	"Authors/contributors include:\n" +
	"\n" +
	"A. Wilcox\n" +
	"Ada Worcester\n" +
	"Alex Dowad\n" +
	"Alex Suykov\n" +
	"Alexander Monakov\n" +
	"Andre McCurdy\n" +
	"Andrew Kelley\n" +
	"Anthony G. Basile\n" +
	"Aric Belsito\n" +
	"Arvid Picciani\n" +
	"Bartosz Brachaczek\n" +
	"Benjamin Peterson\n" +
	"Bobby Bingham\n" +
	"Boris Brezillon\n" +
	"Brent Cook\n" +
	"Chris Spiegel\n" +
	"Cl\u00e9ment Vasseur\n" +
	"Daniel Micay\n" +
	"Daniel Sabogal\n" +
	"Daurnimator\n" +
	"David Carlier\n" +
	"David Edelsohn\n" +
	"Denys Vlasenko\n" +
	"Dmitry Ivanov\n" +
	"Dmitry V. Levin\n" +
	"Drew DeVault\n" +
	"Emil Renner Berthing\n" +
	"Fangrui Song\n" +
	"Felix Fietkau\n" +
	"Felix Janda\n" +
	"Gianluca Anzolin\n" +
	"Hauke Mehrtens\n" +
	"He X\n" +
	"Hiltjo Posthuma\n" +
	"Isaac Dunham\n" +
	"Jaydeep Patil\n" +
	"Jens Gustedt\n" +
	"Jeremy Huntwork\n" +
	"Jo-Philipp Wich\n" +
	"Joakim Sindholt\n" +
	"John Spencer\n" +
	"Julien Ramseier\n" +
	"Justin Cormack\n" +
	"Kaarle Ritvanen\n" +
	"Khem Raj\n" +
	"Kylie McClain\n" +
	"Leah Neukirchen\n" +
	"Luca Barbato\n" +
	"Luka Perkov\n" +
	"M Farkas-Dyck (Strake)\n" +
	"Mahesh Bodapati\n" +
	"Markus Wichmann\n" +
	"Masanori Ogino\n" +
	"Michael Clark\n" +
	"Michael Forney\n" +
	"Mikhail Kremnyov\n" +
	"Natanael Copa\n" +
	"Nicholas J. Kain\n" +
	"orc\n" +
	"Pascal Cuoq\n" +
	"Patrick Oppenlander\n" +
	"Petr Hosek\n" +
	"Petr Skocik\n" +
	"Pierre Carrier\n" +
	"Reini Urban\n" +
	"Rich Felker\n" +
	"Richard Pennington\n" +
	"Ryan Fairfax\n" +
	"Samuel Holland\n" +
	"Segev Finer\n" +
	"Shiz\n" +
	"sin\n" +
	"Solar Designer\n" +
	"Stefan Kristiansson\n" +
	"Stefan O'Rear\n" +
	"Szabolcs Nagy\n" +
	"Timo Ter\u00e4s\n" +
	"Trutz Behn\n" +
	"Valentin Ochs\n" +
	"Will Dietz\n" +
	"William Haddon\n" +
	"William Pitcock\n" +
	"\n" +
	"Portions of this software are derived from third-party works licensed\n" +
	"under terms compatible with the above MIT license:\n" +
	"\n" +
	"The TRE regular expression implementation (src/regex/reg* and\n" +
	"src/regex/tre*) is Copyright \u00a9 2001-2008 Ville Laurikari and licensed\n" +
	"under a 2-clause BSD license (license text in the source files). The\n" +
	"included version has been heavily modified by Rich Felker in 2012, in\n" +
	"the interests of size, simplicity, and namespace cleanliness.\n" +
	"\n" +
	"Much of the math library code (src/math/* and src/complex/*) is\n" +
	"Copyright \u00a9 1993,2004 Sun Microsystems or\n" +
	"Copyright \u00a9 2003-2011 David Schultz or\n" +
	"Copyright \u00a9 2003-2009 Steven G. Kargl or\n" +
	"Copyright \u00a9 2003-2009 Bruce D. Evans or\n" +
	"Copyright \u00a9 2008 Stephen L. Moshier or\n" +
	"Copyright \u00a9 2017-2018 Arm Limited\n" +
	"and labelled as such in comments in the individual source files. All\n" +
	"have been licensed under extremely permissive terms.\n" +
	"\n" +
	"The ARM memcpy code (src/string/arm/memcpy.S) is Copyright \u00a9 2008\n" +
	"The Android Open Source Project and is licensed under a two-clause BSD\n" +
	"license. It was taken from Bionic libc, used on Android.\n" +
	"\n" +
	"The AArch64 memcpy and memset code (src/string/aarch64/*) are\n" +
	"Copyright \u00a9 1999-2019, Arm Limited.\n" +
	"\n" +
	"The implementation of DES for crypt (src/crypt/crypt_des.c) is\n" +
	"Copyright \u00a9 1994 David Burren. It is licensed under a BSD license.\n" +
	"\n" +
	"The implementation of blowfish crypt (src/crypt/crypt_blowfish.c) was\n" +
	"originally written by Solar Designer and placed into the public\n" +
	"domain. The code also comes with a fallback permissive license for use\n" +
	"in jurisdictions that may not recognize the public domain.\n" +
	"\n" +
	"The smoothsort implementation (src/stdlib/qsort.c) is Copyright \u00a9 2011\n" +
	"Valentin Ochs and is licensed under an MIT-style license.\n" +
	"\n" +
	"The x86_64 port was written by Nicholas J. Kain and is licensed under\n" +
	"the standard MIT terms.\n" +
	"\n" +
	"The mips and microblaze ports were originally written by Richard\n" +
	"Pennington for use in the ellcc project. The original code was adapted\n" +
	"by Rich Felker for build system and code conventions during upstream\n" +
	"integration. It is licensed under the standard MIT terms.\n" +
	"\n" +
	"The mips64 port was contributed by Imagination Technologies and is\n" +
	"licensed under the standard MIT terms.\n" +
	"\n" +
	"The powerpc port was also originally written by Richard Pennington,\n" +
	"and later supplemented and integrated by John Spencer. It is licensed\n" +
	"under the standard MIT terms.\n" +
	"\n" +
	"All other files which have no copyright comments are original works\n" +
	"produced specifically for use as part of this library, written either\n" +
	"by Rich Felker, the main author of the library, or by one or more\n" +
	"contibutors listed above. Details on authorship of individual files\n" +
	"can be found in the git version control history of the project. The\n" +
	"omission of copyright and license comments in each file is in the\n" +
	"interest of source tree size.\n" +
	"\n" +
	"In addition, permission is hereby granted for all public header files\n" +
	"(include/* and arch/*/bits/*) and crt files intended to be linked into\n" +
	"applications (crt/*, ldso/dlstart.c, and arch/*/crt_arch.h) to omit\n" +
	"the copyright notice and permission notice otherwise required by the\n" +
	"license, and to use these files without any requirement of\n" +
	"attribution. These files include substantial contributions from:\n" +
	"\n" +
	"Bobby Bingham\n" +
	"John Spencer\n" +
	"Nicholas J. Kain\n" +
	"Rich Felker\n" +
	"Richard Pennington\n" +
	"Stefan Kristiansson\n" +
	"Szabolcs Nagy\n" +
	"\n" +
	"all of whom have explicitly granted such permission.\n" +
	"\n" +
	"This file previously contained text expressing a belief that most of\n" +
	"the files covered by the above exception were sufficiently trivial not\n" +
	"to be subject to copyright, resulting in confusion over whether it\n" +
	"negated the permissions granted in the license. In the spirit of\n" +
	"permissive licensing, and of not having licensing issues being an\n" +
	"obstacle to adoption, that text has been removed.\n" +
	"\n" +
	"----\n" +
	"\n" +
	"##### go-netdb\n" +
	"\n" +
	"* **URL:** https://github.com/dominikh/go-netdb\n" +
	"\n" +
	"----\n" +
	"\n" +
	"Copyright (c) 2012 Dominik Honnef\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of this software and associated documentation files (the\n" +
	"\"Software\"), to deal in the Software without restriction, including\n" +
	"without limitation the rights to use, copy, modify, merge, publish,\n" +
	"distribute, sublicense, and/or sell copies of the Software, and to\n" +
	"permit persons to whom the Software is furnished to do so, subject to\n" +
	"the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be\n" +
	"included in all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.\n" +
	"IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY\n" +
	"CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT,\n" +
	"TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE\n" +
	"SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.\n" +
	"\n" +
	"----\n" +
	"\n" +
	"##### NixOS/nixpkgs\n" +
	"\n" +
	"* **URL:** https://github.com/NixOS/nixpkgs\n" +
	"\n" +
	"----\n" +
	"\n" +
	"Copyright (c) 2003-2025 Eelco Dolstra and the Nixpkgs/NixOS contributors\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of this software and associated documentation files (the\n" +
	"\"Software\"), to deal in the Software without restriction, including\n" +
	"without limitation the rights to use, copy, modify, merge, publish,\n" +
	"distribute, sublicense, and/or sell copies of the Software, and to\n" +
	"permit persons to whom the Software is furnished to do so, subject to\n" +
	"the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be\n" +
	"included in all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND\n" +
	"NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE\n" +
	"LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION\n" +
	"OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION\n" +
	"WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.\n" +
	"\n" +
	"---\n" +
	"```\n" +
	"\n" +
	"## Panel dependencies bundled into the SPA\n" +
	"\n" +
	"These packages contribute JavaScript or generated CSS to `web/dist`. The panel is bundled with Vite and Rolldown; the minifier does not preserve comment banners, so the notices below are shipped here.\n" +
	"\n" +
	"### react 19.3.1\n" +
	"\n" +
	"Source: https://github.com/facebook/react  \n" +
	"Licence: MIT\n" +
	"\n" +
	"```text\n" +
	"MIT License\n" +
	"\n" +
	"Copyright (c) Meta Platforms, Inc. and affiliates.\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### react-dom 19.3.1\n" +
	"\n" +
	"Source: https://github.com/facebook/react  \n" +
	"Licence: MIT\n" +
	"\n" +
	"```text\n" +
	"MIT License\n" +
	"\n" +
	"Copyright (c) Meta Platforms, Inc. and affiliates.\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### scheduler 0.28.0\n" +
	"\n" +
	"Source: https://github.com/facebook/react  \n" +
	"Licence: MIT\n" +
	"\n" +
	"```text\n" +
	"MIT License\n" +
	"\n" +
	"Copyright (c) Meta Platforms, Inc. and affiliates.\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### react-router 7.18.4\n" +
	"\n" +
	"Source: https://github.com/remix-run/react-router  \n" +
	"Licence: MIT\n" +
	"\n" +
	"```text\n" +
	"MIT License\n" +
	"\n" +
	"Copyright (c) React Training LLC 2015-2019\n" +
	"Copyright (c) Remix Software Inc. 2020-2021\n" +
	"Copyright (c) Shopify Inc. 2022-2023\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### react-router-dom 7.18.4\n" +
	"\n" +
	"Source: https://github.com/remix-run/react-router  \n" +
	"Licence: MIT\n" +
	"\n" +
	"```text\n" +
	"MIT License\n" +
	"\n" +
	"Copyright (c) React Training LLC 2015-2019\n" +
	"Copyright (c) Remix Software Inc. 2020-2021\n" +
	"Copyright (c) Shopify Inc. 2022-2023\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### cookie 1.1.1\n" +
	"\n" +
	"Source: https://github.com/jshttp/cookie  \n" +
	"Licence: MIT\n" +
	"\n" +
	"```text\n" +
	"(The MIT License)\n" +
	"\n" +
	"Copyright (c) 2012-2014 Roman Shtylman <shtylman@gmail.com>\n" +
	"Copyright (c) 2015 Douglas Christopher Wilson <doug@somethingdoug.com>\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of this software and associated documentation files (the\n" +
	"'Software'), to deal in the Software without restriction, including\n" +
	"without limitation the rights to use, copy, modify, merge, publish,\n" +
	"distribute, sublicense, and/or sell copies of the Software, and to\n" +
	"permit persons to whom the Software is furnished to do so, subject to\n" +
	"the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be\n" +
	"included in all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED 'AS IS', WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.\n" +
	"IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY\n" +
	"CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT,\n" +
	"TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE\n" +
	"SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### set-cookie-parser 2.7.3\n" +
	"\n" +
	"Source: https://github.com/nfriedly/set-cookie-parser  \n" +
	"Licence: MIT\n" +
	"\n" +
	"```text\n" +
	"The MIT License (MIT)\n" +
	"\n" +
	"Copyright (c) 2015 Nathan Friedly <nathan@nfriedly.com> (http://nfriedly.com/)\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in\n" +
	"all copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN\n" +
	"THE SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### tailwindcss 4.3.3\n" +
	"\n" +
	"Source: https://github.com/tailwindlabs/tailwindcss  \n" +
	"Licence: MIT\n" +
	"\n" +
	"```text\n" +
	"MIT License\n" +
	"\n" +
	"Copyright (c) Tailwind Labs, Inc.\n" +
	"\n" +
	"Permission is hereby granted, free of charge, to any person obtaining a copy\n" +
	"of this software and associated documentation files (the \"Software\"), to deal\n" +
	"in the Software without restriction, including without limitation the rights\n" +
	"to use, copy, modify, merge, publish, distribute, sublicense, and/or sell\n" +
	"copies of the Software, and to permit persons to whom the Software is\n" +
	"furnished to do so, subject to the following conditions:\n" +
	"\n" +
	"The above copyright notice and this permission notice shall be included in all\n" +
	"copies or substantial portions of the Software.\n" +
	"\n" +
	"THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR\n" +
	"IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,\n" +
	"FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE\n" +
	"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER\n" +
	"LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE\n" +
	"SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"## Fonts shipped with the panel\n" +
	"\n" +
	"### Inter (latin subset, variable 400\u2013600)\n" +
	"\n" +
	"Files: `web/public/assets/fonts/inter-latin-400-600-normal.woff2`\n" +
	"Revision: Inter v20 from Google Fonts, subset to latin (see the file header\n" +
	"below). Source: https://github.com/rsms/inter  \n" +
	"Licence: SIL Open Font License 1.1  \n" +
	"Copyright (c) 2016 The Inter Project Authors.\n" +
	"\n" +
	"### IBM Plex Mono (latin 400 and 500)\n" +
	"\n" +
	"Files: `web/public/assets/fonts/ibm-plex-mono-latin-400-normal.woff2`,\n" +
	"`web/public/assets/fonts/ibm-plex-mono-latin-500-normal.woff2`\n" +
	"Source: https://github.com/IBM/plex  \n" +
	"Licence: SIL Open Font License 1.1  \n" +
	"Copyright 2017 IBM Corp. All rights reserved.\n" +
	"\n" +
	"### Inter OFL text (as shipped in the repository)\n" +
	"\n" +
	"```text\n" +
	"Inter (latin subset, variable wght 400-600)\n" +
	"Source: the Google Fonts CSS API (family=Inter:wght@400..600, a Chrome User-Agent), Inter v20\n" +
	"File: inter-latin-400-600-normal.woff2 (sha256 3100e775e8616cd2611beecfa23a4263d7037586789b43f035236a2e6fbd4c62)\n" +
	"Upstream: https://github.com/rsms/inter\n" +
	"\n" +
	"Copyright (c) 2016 The Inter Project Authors (https://github.com/rsms/inter)\n" +
	"\n" +
	"This Font Software is licensed under the SIL Open Font License, Version 1.1.\n" +
	"This license is copied below, and is also available with a FAQ at:\n" +
	"http://scripts.sil.org/OFL\n" +
	"\n" +
	"-----------------------------------------------------------\n" +
	"SIL OPEN FONT LICENSE Version 1.1 - 26 February 2007\n" +
	"-----------------------------------------------------------\n" +
	"\n" +
	"PREAMBLE\n" +
	"The goals of the Open Font License (OFL) are to stimulate worldwide\n" +
	"development of collaborative font projects, to support the font creation\n" +
	"efforts of academic and linguistic communities, and to provide a free and\n" +
	"open framework in which fonts may be shared and improved in partnership\n" +
	"with others.\n" +
	"\n" +
	"The OFL allows the licensed fonts to be used, studied, modified and\n" +
	"redistributed freely as long as they are not sold by themselves. The\n" +
	"fonts, including any derivative works, can be bundled, embedded,\n" +
	"redistributed and/or sold with any software provided that any reserved\n" +
	"names are not used by derivative works. The fonts and derivatives,\n" +
	"however, cannot be released under any other type of license. The\n" +
	"requirement for fonts to remain under this license does not apply\n" +
	"to any document created using the fonts or their derivatives.\n" +
	"\n" +
	"DEFINITIONS\n" +
	"\"Font Software\" refers to the set of files released by the Copyright\n" +
	"Holder(s) under this license and clearly marked as such. This may\n" +
	"include source files, build scripts and documentation.\n" +
	"\n" +
	"\"Reserved Font Name\" refers to any names specified as such after the\n" +
	"copyright statement(s).\n" +
	"\n" +
	"\"Original Version\" refers to the collection of Font Software components as\n" +
	"distributed by the Copyright Holder(s).\n" +
	"\n" +
	"\"Modified Version\" refers to any derivative made by adding to, deleting,\n" +
	"or substituting -- in part or in whole -- any of the components of the\n" +
	"Original Version, by changing formats or by porting the Font Software to a\n" +
	"new environment.\n" +
	"\n" +
	"\"Author\" refers to any designer, engineer, programmer, technical\n" +
	"writer or other person who contributed to the Font Software.\n" +
	"\n" +
	"PERMISSION & CONDITIONS\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of the Font Software, to use, study, copy, merge, embed, modify,\n" +
	"redistribute, and sell modified and unmodified copies of the Font\n" +
	"Software, subject to the following conditions:\n" +
	"\n" +
	"1) Neither the Font Software nor any of its individual components,\n" +
	"in Original or Modified Versions, may be sold by itself.\n" +
	"\n" +
	"2) Original or Modified Versions of the Font Software may be bundled,\n" +
	"redistributed and/or sold with any software, provided that each copy\n" +
	"contains the above copyright notice and this license. These can be\n" +
	"included either as stand-alone text files, human-readable headers or\n" +
	"in the appropriate machine-readable metadata fields within text or\n" +
	"binary files as long as those fields can be easily viewed by the user.\n" +
	"\n" +
	"3) No Modified Version of the Font Software may use the Reserved Font\n" +
	"Name(s) unless explicit written permission is granted by the corresponding\n" +
	"Copyright Holder. This restriction only applies to the primary font name as\n" +
	"presented to the users.\n" +
	"\n" +
	"4) The name(s) of the Copyright Holder(s) or the Author(s) of the Font\n" +
	"Software shall not be used to promote, endorse or advertise any\n" +
	"Modified Version, except to acknowledge the contribution(s) of the\n" +
	"Copyright Holder(s) and the Author(s) or with their explicit written\n" +
	"permission.\n" +
	"\n" +
	"5) The Font Software, modified or unmodified, in part or in whole,\n" +
	"must be distributed entirely under this license, and must not be\n" +
	"distributed under any other license. The requirement for fonts to\n" +
	"remain under this license does not apply to any document created\n" +
	"using the Font Software.\n" +
	"\n" +
	"TERMINATION\n" +
	"This license becomes null and void if any of the above conditions are\n" +
	"not met.\n" +
	"\n" +
	"DISCLAIMER\n" +
	"THE FONT SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO ANY WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT\n" +
	"OF COPYRIGHT, PATENT, TRADEMARK, OR OTHER RIGHT. IN NO EVENT SHALL THE\n" +
	"COPYRIGHT HOLDER BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY,\n" +
	"WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,\n" +
	"OUT OF THE USE OR INABILITY TO USE THE FONT SOFTWARE OR FROM\n" +
	"OTHER DEALINGS IN THE FONT SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"### IBM Plex Mono OFL text (as shipped in the repository)\n" +
	"\n" +
	"```text\n" +
	"Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-ThinItalic.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-ExtraLight.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-ExtraLightItalic.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-Light.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-LightItalic.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-Regular.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-Italic.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-Medium.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-MediumItalic.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-SemiBold.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-SemiBoldItalic.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-Bold.ttf: Copyright 2017 IBM Corp. All rights reserved. IBMPlexMono-BoldItalic.ttf: Copyright 2017 IBM Corp. All rights reserved.\n" +
	"\n" +
	"This Font Software is licensed under the SIL Open Font License, Version 1.1.\n" +
	"This license is copied below, and is also available with a FAQ at:\n" +
	"http://scripts.sil.org/OFL\n" +
	"\n" +
	"\n" +
	"-----------------------------------------------------------\n" +
	"SIL OPEN FONT LICENSE Version 1.1 - 26 February 2007\n" +
	"-----------------------------------------------------------\n" +
	"\n" +
	"PREAMBLE\n" +
	"The goals of the Open Font License (OFL) are to stimulate worldwide\n" +
	"development of collaborative font projects, to support the font creation\n" +
	"efforts of academic and linguistic communities, and to provide a free and\n" +
	"open framework in which fonts may be shared and improved in partnership\n" +
	"with others.\n" +
	"\n" +
	"The OFL allows the licensed fonts to be used, studied, modified and\n" +
	"redistributed freely as long as they are not sold by themselves. The\n" +
	"fonts, including any derivative works, can be bundled, embedded,\n" +
	"redistributed and/or sold with any software provided that any reserved\n" +
	"names are not used by derivative works. The fonts and derivatives,\n" +
	"however, cannot be released under any other type of license. The\n" +
	"requirement for fonts to remain under this license does not apply\n" +
	"to any document created using the fonts or their derivatives.\n" +
	"\n" +
	"DEFINITIONS\n" +
	"\"Font Software\" refers to the set of files released by the Copyright\n" +
	"Holder(s) under this license and clearly marked as such. This may\n" +
	"include source files, build scripts and documentation.\n" +
	"\n" +
	"\"Reserved Font Name\" refers to any names specified as such after the\n" +
	"copyright statement(s).\n" +
	"\n" +
	"\"Original Version\" refers to the collection of Font Software components as\n" +
	"distributed by the Copyright Holder(s).\n" +
	"\n" +
	"\"Modified Version\" refers to any derivative made by adding to, deleting,\n" +
	"or substituting -- in part or in whole -- any of the components of the\n" +
	"Original Version, by changing formats or by porting the Font Software to a\n" +
	"new environment.\n" +
	"\n" +
	"\"Author\" refers to any designer, engineer, programmer, technical\n" +
	"writer or other person who contributed to the Font Software.\n" +
	"\n" +
	"PERMISSION & CONDITIONS\n" +
	"Permission is hereby granted, free of charge, to any person obtaining\n" +
	"a copy of the Font Software, to use, study, copy, merge, embed, modify,\n" +
	"redistribute, and sell modified and unmodified copies of the Font\n" +
	"Software, subject to the following conditions:\n" +
	"\n" +
	"1) Neither the Font Software nor any of its individual components,\n" +
	"in Original or Modified Versions, may be sold by itself.\n" +
	"\n" +
	"2) Original or Modified Versions of the Font Software may be bundled,\n" +
	"redistributed and/or sold with any software, provided that each copy\n" +
	"contains the above copyright notice and this license. These can be\n" +
	"included either as stand-alone text files, human-readable headers or\n" +
	"in the appropriate machine-readable metadata fields within text or\n" +
	"binary files as long as those fields can be easily viewed by the user.\n" +
	"\n" +
	"3) No Modified Version of the Font Software may use the Reserved Font\n" +
	"Name(s) unless explicit written permission is granted by the corresponding\n" +
	"Copyright Holder. This restriction only applies to the primary font name as\n" +
	"presented to the users.\n" +
	"\n" +
	"4) The name(s) of the Copyright Holder(s) or the Author(s) of the Font\n" +
	"Software shall not be used to promote, endorse or advertise any\n" +
	"Modified Version, except to acknowledge the contribution(s) of the\n" +
	"Copyright Holder(s) and the Author(s) or with their explicit written\n" +
	"permission.\n" +
	"\n" +
	"5) The Font Software, modified or unmodified, in part or in whole,\n" +
	"must be distributed entirely under this license, and must not be\n" +
	"distributed under any other license. The requirement for fonts to\n" +
	"remain under this license does not apply to any document created\n" +
	"using the Font Software.\n" +
	"\n" +
	"TERMINATION\n" +
	"This license becomes null and void if any of the above conditions are\n" +
	"not met.\n" +
	"\n" +
	"DISCLAIMER\n" +
	"THE FONT SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND,\n" +
	"EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO ANY WARRANTIES OF\n" +
	"MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT\n" +
	"OF COPYRIGHT, PATENT, TRADEMARK, OR OTHER RIGHT. IN NO EVENT SHALL THE\n" +
	"COPYRIGHT HOLDER BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY,\n" +
	"INCLUDING ANY GENERAL, SPECIAL, INDIRECT, INCIDENTAL, OR CONSEQUENTIAL\n" +
	"DAMAGES, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING\n" +
	"FROM, OUT OF THE USE OR INABILITY TO USE THE FONT SOFTWARE OR FROM\n" +
	"OTHER DEALINGS IN THE FONT SOFTWARE.\n" +
	"```\n" +
	"\n" +
	"## Build-only packages (not shipped)\n" +
	"\n" +
	"These packages run during development or the build and contribute no source\n" +
	"code to either binary or to `web/dist`. They are therefore not part of the\n" +
	"shipped-code notice inventory.\n" +
	"\n" +
	"| Package | Version | Licence | Why it is not shipped |\n" +
	"|---|---|---|---|\n" +
	"| `@tailwindcss/vite` | 4.3.3 | MIT | Vite plugin that runs the CSS build |\n" +
	"| `@tailwindcss/node` | 4.3.3 | MIT | Tailwind build engine, build only |\n" +
	"| `@tailwindcss/oxide` | 4.3.3 | MIT | Native Tailwind scanner, build only |\n" +
	"| `vite` | 8.3.5 | MIT | Bundler and dev server |\n" +
	"| `rolldown` | 1.2.15 | MIT | Bundler used by Vite at build time |\n" +
	"| `lightningcss` | 1.33.0 | MPL-2.0 | CSS transformer/minifier; its parser/transformer code is not linked into the output, only the generated CSS is shipped |\n" +
	"| `typescript` | 6.0.3 | Apache-2.0 | Type-checker, build only |\n" +
	"| `oxlint` | 1.89.0 | MIT | Linter, build only |\n" +
	"| remaining `@types/*`, `@jridgewell/*`, `@oxc-project/*`, `@rolldown/*`, `enhanced-resolve`, `fdir`, `graceful-fs`, `jiti`, `magic-string`, `nanoid`, `picocolors`, `picomatch`, `postcss`, `source-map-js`, `tapable`, `tinyglobby`, `undici-types` | lockfile versions | as declared in `web/package-lock.json` | development, type or build tooling only |\n" +
	"\n" +
	"The Go toolchain also links its own runtime; its BSD licence and patents\n" +
	"notice appear above. Node.js is a build dependency and is not distributed\n" +
	"with Hangar.\n"
