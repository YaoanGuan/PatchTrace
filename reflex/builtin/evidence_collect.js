// Built-in reflex: evidence_collect.
//
// Runs exactly one caller-supplied command and always finishes with an
// objective fact. Success, non-zero exit and transport failure are all
// reported truthfully; a failure never looks like success and the script never
// throws after the tool call.
//
// Entry point contract: run(a, read, step, occurrence).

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

function run(a, read, step, occurrence) {
  if (!a || typeof a.command !== "string" || a.command.trim() === "") {
    throw new Error("evidence_collect: args.command is required");
  }
  var command = a.command;

  var execArgs = { command: command };
  if (typeof a.workdir === "string" && a.workdir !== "") {
    execArgs.workdir = a.workdir;
  }

  var r;
  try {
    r = execute({ name: "bash", arguments: execArgs });
  } catch (e) {
    var reason = oneLine(String(e && e.message ? e.message : e), 200);
    finish("command=" + command + " could-not-run: " + reason);
    return;
  }

  var exitCode = Number(r.exit_code);
  var fact;
  if (exitCode === 0) {
    var stdout = String(r.stdout);
    var digest = oneLine(stdout, 120);
    if (digest === "") {
      digest = "(empty)";
    }
    fact = "command=" + command + " exit=0" +
      " stdout_bytes=" + byteLen(stdout) +
      " stdout_digest=" + digest;
  } else {
    var stderr = oneLine(String(r.stderr), 200);
    if (stderr === "") {
      stderr = "(empty)";
    }
    fact = "command=" + command + " exit=" + exitCode + " stderr=" + stderr;
  }
  finish(fact);
}
