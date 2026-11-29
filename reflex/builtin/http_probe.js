// Built-in reflex: http_probe.
//
// Sends one bounded HTTP request with curl and reports a compact, objective
// observation. The full body, header values and cookies never enter the fact:
// only the request host, status code, header count, body byte length and a
// short single-line digest are surfaced.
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
    throw new Error("http_probe: args.url is required");
  }
  var url = a.url;
  if (url.indexOf("http://") !== 0 && url.indexOf("https://") !== 0) {
    throw new Error("http_probe: url must start with http:// or https://");
  }

  var headerParts = [];
  if (a.headers !== undefined && a.headers !== null) {
    if (typeof a.headers !== "object" || Array.isArray(a.headers)) {
      throw new Error("http_probe: args.headers must be an object");
    }
    var names = Object.keys(a.headers);
    for (var i = 0; i < names.length; i++) {
      var name = names[i];
      var value = a.headers[name];
      if (value === undefined || value === null) {
        continue;
      }
      headerParts.push("-H " + shQuote(name + ": " + String(value)));
    }
  }

  // The URL is LLM-authored JSON, so it is shell-quoted exactly like header
  // values. Without quoting, a normal URL containing & backgrounds curl and
  // makes bash run the rest as an assignment, while ;, $(), backticks, spaces
  // and # inject or comment out the remainder of the command.
  var parts = ["curl", "-sS", "-D", "-", "--max-redirs", "0", "--max-time", "20", shQuote(url)];
  var cmd = parts.join(" ");
  if (headerParts.length > 0) {
    cmd += " " + headerParts.join(" ");
  }

  var r = execute({ name: "bash", arguments: { command: cmd } });
  var stdout = String(r.stdout);

  // Split the curl -D - output into the header block and the body at the first
  // blank line, tolerating CRLF and LF line endings.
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
    if (line !== "") {
      headerCount += 1;
    }
  }

  var digest = oneLine(body, 120);
  var fact = "http_probe host=" + hostOf(url) +
    " status=" + status +
    " headers=" + headerCount +
    " body_bytes=" + byteLen(body) +
    ' body_digest="' + digest + '"';

  var exitCode = Number(r.exit_code);
  if (exitCode !== 0) {
    fact += " exit=" + exitCode + ' stderr="' + oneLine(String(r.stderr), 200) + '"';
  }

  finish(fact);
}
