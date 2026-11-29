// Built-in reflex: fingerprint_lookup.
//
// Sends one bounded HTTP request with curl and reports objective header facts
// for the Go fingerprint router to classify. The script deliberately does NOT
// name a product or a version: it only surfaces the Server and X-Powered-By
// header values (single-line, length-bounded) plus status, header count and
// body byte length. Body content never enters the fact.
//
// Entry point contract: run(a, read, step, occurrence). Arguments arrive as the
// plain JSON object `a`. Validation happens before the single execute() call so
// a malformed invocation can never reach the sandbox.

function byteLen(s) {
  var n = 0;
  for (var i = 0; i < s.length; i++) {
    var c = s.charCodeAt(i);
    if (c < 0x80) {
      n += 1;
    } else if (c < 0x800) {
      n += 2;
    } else if (c >= 0xd800 && c <= 0xdbff) {
      n += 4;
      i += 1;
    } else {
      n += 3;
    }
  }
  return n;
}

function oneLine(s, limit) {
  var t = s.replace(/[\u0000-\u001f\u007f]+/g, " ").replace(/\s+/g, " ").trim();
  if (limit > 0 && t.length > limit) {
    t = t.substring(0, limit);
  }
  return t;
}

// hostOf extracts the authority without path, query or fragment and without any
// userinfo, so credentials embedded in a URL cannot leak into the fact.
function hostOf(url) {
  var rest = url;
  var scheme = rest.indexOf("://");
  if (scheme >= 0) {
    rest = rest.substring(scheme + 3);
  }
  var cut = rest.length;
  var marks = ["/", "?", "#"];
  for (var i = 0; i < marks.length; i++) {
    var at = rest.indexOf(marks[i]);
    if (at >= 0 && at < cut) {
      cut = at;
    }
  }
  var authority = rest.substring(0, cut);
  var userAt = authority.lastIndexOf("@");
  if (userAt >= 0) {
    authority = authority.substring(userAt + 1);
  }
  return authority;
}

function shQuote(s) {
  var quoted = "'";
  for (var i = 0; i < s.length; i++) {
    var ch = s.charAt(i);
    if (ch === "'") {
      quoted += "'\\''";
    } else {
      quoted += ch;
    }
  }
  return quoted + "'";
}

function run(a, read, step, occurrence) {
  if (!a || typeof a.url !== "string" || a.url.trim() === "") {
    throw new Error("fingerprint_lookup: args.url is required");
  }
  var url = a.url;
  if (url.indexOf("http://") !== 0 && url.indexOf("https://") !== 0) {
    throw new Error("fingerprint_lookup: url must start with http:// or https://");
  }

  // Same bounded probe as http_probe: one request, no redirects, quoted URL.
  var cmd = ["curl", "-sS", "-D", "-", "--max-redirs", "0", "--max-time", "20", shQuote(url)].join(" ");
  var r = execute({ name: "bash", arguments: { command: cmd } });
  var stdout = String(r.stdout);

  // Split the first header block from the body at the first blank line,
  // tolerating CRLF and LF line endings.
  var hdrEnd;
  var bodyStart;
  var crlf = stdout.indexOf("\r\n\r\n");
  if (crlf >= 0) {
    hdrEnd = crlf;
    bodyStart = crlf + 4;
  } else {
    var lf = stdout.indexOf("\n\n");
    if (lf >= 0) {
      hdrEnd = lf;
      bodyStart = lf + 2;
    } else {
      hdrEnd = stdout.length;
      bodyStart = stdout.length;
    }
  }
  var headText = stdout.substring(0, hdrEnd);
  var body = stdout.substring(bodyStart);

  var lines = headText.split("\n");
  var status = 0;
  var headerCount = 0;
  var seenStatus = false;
  var server = "";
  var poweredBy = "";
  for (var li = 0; li < lines.length; li++) {
    var line = lines[li];
    if (line.length > 0 && line.charAt(line.length - 1) === "\r") {
      line = line.substring(0, line.length - 1);
    }
    if (!seenStatus) {
      if (line.indexOf("HTTP/") === 0) {
        var sp = line.split(" ");
        if (sp.length >= 2) {
          var parsed = parseInt(sp[1], 10);
          if (!isNaN(parsed)) {
            status = parsed;
          }
        }
        seenStatus = true;
      }
      continue;
    }
    if (line === "") {
      continue;
    }
    headerCount += 1;
    var colon = line.indexOf(":");
    if (colon > 0) {
      var name = line.substring(0, colon).trim().toLowerCase();
      var value = line.substring(colon + 1).trim();
      if (name === "server" && server === "") {
        server = value;
      } else if (name === "x-powered-by" && poweredBy === "") {
        poweredBy = value;
      }
    }
  }

  // The Go router matches the quoted header values; missing headers stay an
  // empty quoted string rather than a placeholder.
  var fact = "fingerprint_lookup host=" + hostOf(url) +
    " status=" + status +
    ' server="' + oneLine(server, 120) + '"' +
    ' x_powered_by="' + oneLine(poweredBy, 120) + '"' +
    " headers=" + headerCount +
    " body_bytes=" + byteLen(body);

  var exitCode = Number(r.exit_code);
  if (exitCode !== 0) {
    fact += " exit=" + exitCode + ' stderr="' + oneLine(String(r.stderr), 200) + '"';
  }

  finish(fact);
}
