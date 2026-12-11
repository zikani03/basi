# Run a test with an external Chromium browser

Basi can run its normal UI actions in a Chrome or Chromium browser that is
already running on another machine, using a browser-level CDP WebSocket.
For example, a [Cloudbrowser browser in browser](https://cloudbrowser.tv/browser-in-browser)
workspace provides a separate hosted Chrome desktop with an authorized CDP
connection. Use only a browser and test application that you own or are
permitted to operate.

## Connection

Provide the complete authenticated `wss://` browser endpoint as the private
environment variable `BASI_CDP_ENDPOINT` (including any required path and query).
Do not put the value in source control, shared logs, command-line arguments,
or a published `.basi` file. When a service needs HTTP headers, Basi also accepts
a JSON object of headers in the private `CDP_HEADERS` environment variable.
Do not set unnecessary headers.

The existing `--cdp-endpoint` flag is still available, but passing a credential
through a process environment avoids placing it directly in the command
arguments. An explicit flag overrides the environment; an existing
`CDPEndpoint` field in a .basi file takes precedence over both.
Basi's syntax-test command prints parsed metadata, so keep your
shared test file free of endpoint credentials.

Basi currently installs its matching Playwright runtime and browser binaries
even for CDP runs. The actions in this example execute in the remote browser.
CDP attachment uses Chromium, not the Firefox engine.

## Use one self-contained fixture

The following generator uses Python 3's standard library to make a test file
containing a tiny workshop form as a data URL. It does not need a staging server
or any real user records.

```python
from pathlib import Path
from urllib.parse import quote

html = """<!doctype html><meta charset="utf-8">
<h1>Workshop draft</h1>
<label for="draft">Draft note</label>
<input id="draft"><button id="save" type="button">Save draft</button>
<p id="receipt" role="status"></p>
<script>
document.querySelector("#save").onclick = () => {
    document.querySelector("#receipt").textContent =
        "Draft saved: " + document.querySelector("#draft").value;
};
</script>"""

url = "data:text/html," + quote(html, safe="")
Path("receipt.basi").write_text(
    f'URL : "{url}"\n'
    'Headless : "yes"\n'
    '---\n'
    'Fill "#draft" "Workshop ALPHA"\n'
    'Click "#save"\n'
    'Find "#receipt"\n'
    'ExpectText "#receipt" "Draft saved: Workshop ALPHA"\n'
    'Screenshot "body" "receipt.png"\n',
    encoding="utf-8",
)
```

With your private endpoint supplied in the environment, run:

```sh
basi run --quiet --output json receipt.basi
```

Check that the result has `passed: true`, one passing run, no failed
steps, and a screenshot showing the synthetic receipt. This verifies that the
click updated the page, rather than assuming a click without an exception
means the application action succeeded.

## Browser and application lifetimes

Basi creates a separate browser context and a new page. The test does not
reuse the original browser's default context or its saved login state.
A successful run closes its Playwright connection; the external browser is
still managed by the provider or its owner. Stop or pause that browser
separately when it is no longer needed.

For a real web application, the remote browser must be able to reach the test
URL. In a remote session `localhost` refers to the browser's machine, not the
machine running Basi. The self-contained fixture above deliberately requires
no network access. Do not open an internal development server to the public
just to run a test.
