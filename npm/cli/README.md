# outcast

Signs your computer in to a Cast, an [Outcast](https://github.com/neuronfndn/outcast)
server for Git, so that `git clone`, `pull` and `push` need no keys or tokens.

    npm install -g @outcasts/cli
    outcast login cast.example.com

The browser opens and asks for your passkey. On a machine without a browser it
shows a code to type in on another device.

    outcast push      # push this branch and open a push request
    outcast status    # where this machine is signed in
    outcast logout

It needs Git. It runs on macOS, Linux and Windows, on x64 and arm64.
