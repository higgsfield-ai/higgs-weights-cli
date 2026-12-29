# MAGI-2 Model Weights

Run these commands on the machine that will store the weights. MAGI-2 needs about 1.03 TB of free space. For a single RTX PRO 6000, see [Magi-2 Local](#magi-2-local).

## 1. Install higgs

macOS and Linux, arm64 and amd64. Requires Bash, curl and either sha256sum or shasum.

```bash
sh -c "$(curl -fsSL https://raw.githubusercontent.com/higgsfield-ai/higgs-weights-cli/main/tools/install.sh)"
```

If your shell cannot find `higgs`, run `export PATH="$HOME/.local/bin:$PATH"`.

## 2. Sign in with your Higgsfield API key

```bash
higgs auth login
```

The CLI opens [API keys](https://open.higgsfield.ai/api-keys) in your browser and prints the link in the terminal. Create a key, paste the full key into the terminal and press Enter. Input is hidden.

Use `higgs auth login --no-browser` to open the link yourself. On servers without a system keyring, set `HIGGSFIELD_API_KEY` through your secret manager.

## 3. Download the weights

Run this in an empty directory with enough free space.

```bash
higgs download magi-2 --local-dir .
```

Weights go under `./ckpt/`. The model documents go in the current directory. Repeat the same command to resume.

**Preview the download**

```bash
higgs download magi-2 --local-dir . --dry-run
```

**Download only the base model**

```bash
higgs download magi-2 ckpt/base/ --local-dir .
```

## Magi-2 Local

Run Magi-2 Local on **one NVIDIA RTX PRO 6000 Blackwell (96 GB)**. The default configuration uses a Linux host with 214 GiB of system RAM. Reserve 380 GB of disk space for the weights and extra space for generated videos.

> The CLI supports Magi-2 Local. The weights will be available separately.

**Preview the download**

```bash
higgs info magi-2-local
higgs download magi-2-local --dry-run
```

**Download to a separate directory**

```bash
higgs download magi-2-local --local-dir ./magi-2-local
```

Repeat the same command to resume. If you started with `magi-2-for-consumer-gpu`, keep using that alias and directory. Both names use a fixed revision, so omit `--revision`.

**Run on the RTX PRO 6000**

From the directory where you ran the download, point the inference code to the checkpoints.

```bash
export MAGI2_CKPT_ROOT="$PWD/magi-2-local/ckpt"
```

In the same shell, check out the `rtx-6000-pro` branch of [MAGI-2](https://github.com/higgsfield-ai/MAGI-2/tree/rtx-6000-pro) and follow the [single-GPU guide](https://github.com/higgsfield-ai/MAGI-2/tree/rtx-6000-pro#one-rtx-pro-6000). Skip the checkpoint download and conversion steps. The bundle includes the MXFP8 text encoder.

## License

The higgs CLI and installer are licensed under the [Apache License 2.0](LICENSE).
