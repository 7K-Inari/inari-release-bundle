# Inari Keycloak theme sources

The custom presentation in `login/resources/css/inari.css` and the accessible
label association in `login/resources/js/inari.js` are maintained by Inari.
The following files are vendored verbatim from the MIT-licensed
`7k-design-system` npm package:

- Package version: `1.5.3`
- Tarball: https://registry.npmjs.org/7k-design-system/-/7k-design-system-1.5.3.tgz
- SHA-512 integrity: `sha512-ydGlbL642Qs4xE6W+O/jDBpeIrV5XwklqKofnJzy1FwPQV9x+msGErrYzxsPHqIcV34Lx+D3/nyQjEng0YAm0w==`
- License: `DESIGN-SYSTEM-LICENSE`

| Packaged source | Theme destination |
| --- | --- |
| `dist/tokens.css` | `login/resources/css/ds-tokens.css` |
| `dist/projects.css` | `login/resources/css/ds-projects.css` |
| `dist/build/icons/icon-inari.svg` | `login/resources/img/icon-inari.svg` |
| `dist/fonts/Geist-Variable.woff2` | `login/resources/fonts/Geist-Variable.woff2` |
| `dist/fonts/GeistMono-Variable.woff2` | `login/resources/fonts/GeistMono-Variable.woff2` |

The theme inherits Keycloak `26.8.1`'s `keycloak.v2` login templates and parent
resources. No Keycloak template or JavaScript source is vendored here.

When refreshing the design-system pin, update every vendored file from the same
tarball, update the version/integrity above, retain the license, and run the
chart, desktop/mobile browser, accessibility, fresh-install, and upgrade checks.
