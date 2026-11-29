// Built-in reflex: stop_on_marker.
//
// Runs one caller-supplied command and refutes the current chain when a required
// marker is absent from stdout, or when the command exits 404-like. When the
// marker is present the chain continues.
//
// The refute branch must report a fact and Stop together. The runtime exposes
// that through the additive structured finish form finish({fact, stop}); using
// stop() alone would lose the fact and finish(fact) alone would not stop.
//
// Entry point contract: run(a, read, step, occurrence).

function run(a, read, step, occurrence) {
  if (!a || typeof a.command !== "string" || a.command.trim() === "") {
    throw new Error("stop_on_marker: args.command is required");
  }
  if (typeof a.marker !== "string" || a.marker === "") {
    throw new Error("stop_on_marker: args.marker is required");
  }
  var command = a.command;
  var marker = a.marker;

  var r = execute({ name: "bash", arguments: { command: command } });
  var stdout = String(r.stdout);
  var exitCode = Number(r.exit_code);
  var found = stdout.indexOf(marker) >= 0;

  if (!found || exitCode === 404) {
    finish({
      fact: 'marker "' + marker + '" not found in output of ' + command +
        "; chain refuted (exit=" + exitCode + ")",
      stop: true
    });
    return;
  }

  finish('marker "' + marker + '" found in output of ' + command);
}
