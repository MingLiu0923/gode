# Local Mermaid renderer

Gode embeds the [Mermaid 12.4.1 npm package](https://www.npmjs.com/package/mermaid/v/12.4.1) browser bundle. The gzip file contains the unmodified `package/dist/mermaid.min.js`, including the upstream license notices. The accompanying [MIT license](LICENSE) comes from the same package.

- SHA-512 of the npm tarball (base64) `8uCLCSeow+N6CrNzAB54lbNFipC1DOPXZeOTeSlfvJaNUohg0A9eebmJNxs4Ik/OyEDqmF2thvyCzkwkmNnTtg==`
- SHA-256 of the decompressed JavaScript `9b5293fd4b93ee841010d1089147c585d2a29a7f9605070d2a0d8d3c32f90820`

To update, use `npm pack --ignore-scripts mermaid@<version>` in a temporary directory. Verify the tarball against the registry integrity value, copy the license and gzip the browser bundle with no timestamp. Update these hashes and check the preview on a desktop WebView.

The diagram page uses an app-local scheme, disables the Go bridge and serves only the assets listed in the handler. The host passes edits to that page as JSON. Keep the content security policy and strict Mermaid mode when updating the bundle.
