# Compiler inventory fixtures

The `.bz2` fixtures contain only saved `CC`/`CXX` assignments, compressed with
Python's `bz2.compress`. `default.bz2` has only `CHOST`, so the default compiler
applies, and the `CC` of `unknown.bz2` does not tell the family of the compiler.
`prebuilt.bz2` also sets `QA_PREBUILT`, as bash saves a value of several lines.
`local.bz2` has `CHOST` and a function that takes Clang in a local `CC` and `CXX`
with `USE=clang`, as the ebuilds of the LLVM runtimes do.

The ELF fixtures are relocatable objects compiled from `sample.c`, with GCC
and Clang. To regenerate from this directory, replace `/path/to/testdata`
with its absolute path so DWARF contains `/fixture`, not a workspace path:

```sh
gcc -g -gdwarf-4 -fdebug-prefix-map=/path/to/testdata=/fixture -c sample.c -o gcc.elf
clang -g -gdwarf-4 -fdebug-prefix-map=/path/to/testdata=/fixture -c sample.c -o clang.elf
objcopy --strip-debug gcc.elf hint-only.elf
objcopy --strip-debug clang.elf clang-hint.elf
gcc -c rust.c -o rust.elf
objcopy --remove-section=.comment rust.elf
```

`hint-only.elf` retains GCC's `.comment` but has no DWARF producer. It must
remain indeterminate, even though its actual compiler is known to the test.
`clang-hint.elf` is the same of Clang: a package that has only such files is not
one of the default compiler.

`rust.elf` has the path of a source of Rust's core library among its constants,
as the panics of every Rust program do, and nothing else of Rust.
