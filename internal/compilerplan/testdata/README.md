# Compiler inventory fixtures

The `.bz2` fixtures contain only saved `CC`/`CXX` assignments (or `CHOST`
for the indeterminate case), compressed with Python's `bz2.compress`.
`prebuilt.bz2` also sets `QA_PREBUILT`, as bash saves a value of several lines.

The ELF fixtures are relocatable objects compiled from `sample.c`, with GCC
and Clang. To regenerate from this directory, replace `/path/to/testdata`
with its absolute path so DWARF contains `/fixture`, not a workspace path:

```sh
gcc -g -gdwarf-4 -fdebug-prefix-map=/path/to/testdata=/fixture -c sample.c -o gcc.elf
clang -g -gdwarf-4 -fdebug-prefix-map=/path/to/testdata=/fixture -c sample.c -o clang.elf
objcopy --strip-debug gcc.elf hint-only.elf
```

`hint-only.elf` retains GCC's `.comment` but has no DWARF producer. It must
remain indeterminate, even though its actual compiler is known to the test.
