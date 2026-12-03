# Fontes embutidas

Todas sob SIL Open Font License 1.1, que permite embutir e redistribuir junto do programa. Nenhuma das tres declara Reserved Font Name na linha de copyright, e os arquivos vao sem modificacao e com o nome original. A licenca de cada familia esta ao lado: Inter-OFL.txt, SpaceGrotesk-OFL.txt e JetBrainsMono-OFL.txt.

Baixadas em 2026-12-02 so dos repositorios oficiais de cada familia, por asset de release fixo. Os ZIPs nao publicam digest, entao cada arquivo extraido foi conferido contra o blob git do mesmo caminho no commit da tag (git hash-object igual ao blob da arvore).

| Familia | Versao | Commit da tag | URL do release | sha256 do ZIP |
| --- | --- | --- | --- | --- |
| Inter | v4.1 | e3a3d4c57d5ecc01453a575621882a384c1995a3 | https://github.com/rsms/inter/releases/download/v4.1/Inter-4.1.zip | 9883fdd4a49d4fb66bd8177ba6625ef9a64aa45899767dde3d36aa425756b11e |
| Space Grotesk | 2.0.0 | 7220f5d04813fe83babe76d4fd23e02275021280 | https://github.com/floriankarsten/space-grotesk/releases/download/2.0.0/SpaceGrotesk-2.0.0.zip | 53b415577d4139248555300710bea0d268c7a5be67b93de53b716a9736cabffd |
| JetBrains Mono | v2.304 | cd5227bd1f61dff3bbd6c814ceaf7ffd95e947d9 | https://github.com/JetBrains/JetBrainsMono/releases/download/v2.304/JetBrainsMono-2.304.zip | 6f6376c6ed2960ea8a963cd7387ec9d76e3f629125bc33d1fdcd7eb7012f7bbf |

| Arquivo | Caminho no ZIP | Caminho no repositorio na tag | sha256 |
| --- | --- | --- | --- |
| Inter-Regular.woff2 | web/Inter-Regular.woff2 | docs/font-files/Inter-Regular.woff2 | e06f6b1bc553aaea4e4668023ed0ab0a147129c3107f511bc7d03d361b0ae085 |
| Inter-Medium.woff2 | web/Inter-Medium.woff2 | docs/font-files/Inter-Medium.woff2 | 0ff3e94614e1493eb556314fd247ae6c4a85a7783b4cc86be539940cf83f2a48 |
| Inter-SemiBold.woff2 | web/Inter-SemiBold.woff2 | docs/font-files/Inter-SemiBold.woff2 | 5cb7103e4e605989afebc03d989c79201e54b21b5183db33981f70db9178a301 |
| Inter-OFL.txt | LICENSE.txt | LICENSE.txt | 262481e844521b326f5ecd053e59b98c8b2da78c8ee1bdbb6e8174305e54935a |
| SpaceGrotesk-Medium.woff2 | SpaceGrotesk-2.0.0/woff2/static/SpaceGrotesk-Medium.woff2 | fonts/woff2/static/SpaceGrotesk-Medium.woff2 | f20a85be4c8a74ddad94d46fcce503666498855e5a87755d75cd728d801bbe58 |
| SpaceGrotesk-Bold.woff2 | SpaceGrotesk-2.0.0/woff2/static/SpaceGrotesk-Bold.woff2 | fonts/woff2/static/SpaceGrotesk-Bold.woff2 | 06d705cebbab916f0c0fe82b6c6f4cae06aa07fd6f5ee078421206040326ef63 |
| SpaceGrotesk-OFL.txt | SpaceGrotesk-2.0.0/OFL.txt | OFL.txt | 564ce565c371c5e5bbf286006565a7c9aa55a9f56e7ca58d56e05d649dd61a72 |
| JetBrainsMono-Regular.woff2 | fonts/webfonts/JetBrainsMono-Regular.woff2 | fonts/webfonts/JetBrainsMono-Regular.woff2 | a9cb1cd82332b23a47e3a1239d25d13c86d16c4220695e34b243effa999f45f2 |
| JetBrainsMono-SemiBold.woff2 | fonts/webfonts/JetBrainsMono-SemiBold.woff2 | fonts/webfonts/JetBrainsMono-SemiBold.woff2 | 918edad542a1da608fd2ba8daebaff9ac802309103fe760eed465b8b4e47faf1 |
| JetBrainsMono-OFL.txt | OFL.txt | OFL.txt | 30f0c136e3c88e422d0791acd97238870f9054a9729bc34cf2ff0d4ed8cac4ad |

Pesos usados: Space Grotesk 500 e 700 nos titulos, Inter 400, 500 e 600 no texto, JetBrains Mono 400 e 600 nos nomes. O teste TestEmbeddedFontsMatchTheRecordedChecksums confere esta tabela contra os bytes embutidos no binario.
