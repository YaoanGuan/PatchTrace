// Built-in reflex: stop_on_marker.
//
// Refutes the current chain when a required marker is absent from stdout, or
// when an optional HTTP entry point actually answers 404. When the marker is
// present and (if a URL was probed) the entry is not 404, the chain continues.
//
// Arguments: a.command is required; a.url is optional. When a.url is supplied
// the script builds its own bounded curl probe and parses the real status line,
// because curl exits 0 on an HTTP 404 unless -f is used: the process exit code
// says nothing about the HTTP status. When only a.command is supplied there is
// no HTTP status and only a missing marker refutes.
//
// The refute branch must report a fact and Stop together. The runtime exposes
// that through the additive structured finish form finish({fact, stop}); using
// stop() alone would lose the fact and finish(fact) alone would not stop.
//
// Entry point contract: run(a, read, step, occurrence).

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

// hostOf extracts the authority without path, query or fragment and without any
// userinfo, so credentials embedded in a URL cannot leak into the fact. It
// mirrors http_probe.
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

// parseHTTPStatus reads the first HTTP/ status line from a curl -D - response,
// using the same split rules as http_probe. It returns 0 when no status line is
// present (for example when the connection failed before any response).
function parseHTTPStatus(stdout) {
  var hdrEnd;
  var crlf = stdout.indexOf("\r\n\r\n");
  if (crlf >= 0) {
    hdrEnd = crlf;
  } else {
    var lf = stdout.indexOf("\n\n");
    if (lf >= 0) {
      hdrEnd = lf;
    } else {
      hdrEnd = stdout.length;
    }
  }
  var lines = stdout.substring(0, hdrEnd).split("\n");
  for (var i = 0; i < lines.length; i++) {
    var line = lines[i];
    if (line.length > 0 && line.charAt(line.length - 1) === "\r") {
      line = line.substring(0, line.length - 1);
    }
    if (line.indexOf("HTTP/") === 0) {
      var sp = line.split(" ");
      if (sp.length >= 2) {
        var parsed = parseInt(sp[1], 10);
        if (!isNaN(parsed)) {
          return parsed;
        }
      }
    }
  }
  return 0;
}

function run(a, read, step, occurrence) {
  if (!a || typeof a.command !== "string" || a.command.trim() === "") {
    throw new Error("stop_on_marker: args.command is required");
  }
  if (typeof a.marker !== "string" || a.marker === "") {
    throw new Error("stop_on_marker: args.marker is required");
  }
  var command = a.command;
  var marker = a.marker;
  var urlMode = typeof a.url === "string" && a.url !== "";
  if (urlMode) {
    if (a.url.indexOf("http://") !== 0 && a.url.indexOf("https://") !== 0) {
      throw new Error("stop_on_marker: url must start with http:// or https://");
    }
    // Probe the entry ourselves so the status is authentic. a.command stays
    // required by the contract but is not executed in this mode.
    command = "curl -sS -D - --max-redirs 0 --max-time 20 " + shQuote(a.url);
  }

  var r = execute({ name: "bash", arguments: { command: command } });
  var stdout = String(r.stdout);
  var exitCode = Number(r.exit_code);
  var found = stdout.indexOf(marker) >= 0;

  if (urlMode) {
    var host = hostOf(a.url);
    var status = parseHTTPStatus(stdout);
    if (status === 404 || !found) {
      // State the real trigger. A 404 is named as 404. When no status line was
      // received at all the probe never reached the target, so the fact says
      // "probe failed" instead of blaming the marker.
      var triggers = [];
      if (status === 404) {
        triggers.push("status=404");
      }
      if (status === 0 && !found) {
        triggers.push("probe failed");
      } else if (!found) {
        triggers.push('marker "' + marker + '" not found');
      }
      var state = found ? "present" : "absent";
      finish({
        fact: 'marker "' + marker + '" ' + state + " for host " + host +
          "; chain refuted (" + triggers.join(", ") + ", exit=" + exitCode + ")",
        stop: true
      });
      return;
    }
    finish('marker "' + marker + '" found for host ' + host +
      " (status=" + status + ", exit=" + exitCode + ")");
    return;
  }

  if (!found) {
    finish({
      fact: 'marker "' + marker + '" not found in output of ' + command +
        "; chain refuted (exit=" + exitCode + ")",
      stop: true
    });
    return;
  }

  finish('marker "' + marker + '" found in output of ' + command);
}
