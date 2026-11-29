#!/usr/bin/env python3
"""concat_dirs.py — empaqueta cada subdirectorio de migrations/ en un archivo.

Para cada directorio dentro de migrations/ (ej. d1/, other-engines/) genera
<dir>/<nombre-dir>.txt con el contenido de TODOS los archivos del directorio,
ordenados por nombre, cada uno con un header `-- file: <nombre>`.

El archivo de salida se excluye a sí mismo, así que el script es idempotente.

Uso:
    python3 migrations/concat_dirs.py            # ejecuta sobre migrations/
    python3 migrations/concat_dirs.py /otra/ruta  # ejecuta sobre otra ruta
"""

import sys
from pathlib import Path


def concat_dir(directory: Path) -> Path:
    out = directory / f"{directory.name}.txt"
    files = sorted(
        p for p in directory.iterdir()
        if p.is_file() and p != out
    )
    parts = []
    for f in files:
        parts.append(f"-- ── file: {f.name} " + "─" * max(0, 60 - len(f.name)))
        parts.append(f.read_text(encoding="utf-8", errors="replace").rstrip("\n"))
        parts.append("")
    out.write_text("\n".join(parts) + "\n", encoding="utf-8")
    return out, len(files)


def main() -> int:
    root = Path(sys.argv[1] if len(sys.argv) > 1 else Path(__file__).parent).resolve()
    if not root.is_dir():
        print(f"no es un directorio: {root}", file=sys.stderr)
        return 1
    dirs = sorted(p for p in root.iterdir() if p.is_dir())
    if not dirs:
        print(f"sin subdirectorios en {root}")
        return 0
    for d in dirs:
        out, n = concat_dir(d)
        print(f"{out}  ({n} archivos)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
