# MAGI-2 Model Weights

Run these commands on the machine that will store the weights. MAGI-2 needs about 1.03 TB of free space. Magi-2 Local (INT4) is a separate download of about 380 GB.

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

## Magi-2 Local (INT4)

Use a separate directory for INT4. Check the size and preview the files before downloading.

```bash
higgs info magi-2-local
higgs download magi-2-local --dry-run
higgs download magi-2-local --local-dir ./magi-2-local
```

The default destination is `./magi-2-local`. The alias `magi-2-for-consumer-gpu` keeps its original destination so existing downloads can resume. Repeat the download command to resume. This release includes both `ckpt/text_encoder/` and `ckpt/text_encoder_mxfp8/`. It uses a fixed revision, so omit `--revision`.

## License

The higgs CLI and installer are licensed under the [Apache License 2.0](LICENSE).
