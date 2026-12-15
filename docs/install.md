# Install

WSL runs Linux, so install the Linux build there, not the Windows one.
Pick the newest version on the [releases page](https://github.com/rojcarranza/bam/releases) and put it in `v`:

    v=0.5.0
    mkdir -p ~/.local/bin
    curl -fsSL "https://github.com/rojcarranza/bam/releases/download/v${v}/bam_${v}_linux_amd64.tar.gz" | tar -xz -C ~/.local/bin bam
    bam version

If `bam` is not found, add `export PATH="$HOME/.local/bin:$PATH"` to `~/.bashrc` and open a new terminal.
With Go 1.26 or newer, `go install github.com/rojcarranza/bam/cmd/bam@latest` works too (it installs into `~/go/bin`).

On WSL, `bam open` needs a way to reach the Windows browser:

    sudo apt install wslu
    echo 'export BROWSER=wslview' >> ~/.bashrc

Without it, `bam open` prints the link and you click it. macOS and Windows: download the archive for your system from the same page and put `bam` on your PATH.
