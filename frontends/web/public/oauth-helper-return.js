// The relay half of a navigated provider sign-in (oauth-helper-return.html;
// src/lib/oauth-helper-navigation.ts is the other half). Plain script, never
// bundled: it must run with nothing else of the app loaded.
(function () {
  var CHANNEL = "reliant:oauth-helper";
  var RESULT_TYPE = "reliant:oauth-helper-result";
  var KEYS = ["code", "state", "redirect_uri", "error", "error_description"];

  var params = new URLSearchParams(window.location.hash.slice(1));
  // The code leaves the address bar and history before anything else runs.
  try {
    window.history.replaceState(null, "", window.location.pathname);
  } catch (e) {
    // Best effort: the page is closing anyway.
  }

  var message = { type: RESULT_TYPE };
  for (var i = 0; i < KEYS.length; i++) {
    var value = params.get(KEYS[i]);
    if (value !== null) message[KEYS[i]] = value;
  }

  var title = document.getElementById("title");
  var detail = document.getElementById("detail");
  function show(heading, text) {
    if (title) title.textContent = heading;
    if (detail) detail.textContent = text;
  }

  if (!message.state || typeof BroadcastChannel !== "function") {
    show("Sign-in could not be finished here", "Return to Reliant and start the sign-in again.");
    return;
  }

  var channel = new BroadcastChannel(CHANNEL);
  channel.postMessage(message);
  channel.close();

  if (message.code) {
    show("Signed in", "You can close this tab and return to Reliant.");
  } else {
    show("Sign-in did not complete", message.error_description || message.error || "Return to Reliant and try again.");
  }
  // Only a tab a script opened may close itself; otherwise the text stays.
  window.close();
})();
