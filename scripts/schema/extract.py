#!/usr/bin/env python3
"""Extract a verified Go FileDescriptorSet from the pinned native CLI ELF.

Each descriptor's byte length is recovered from the native Go TypeBuilder's
RawDescriptor slice (pointer, length, capacity). No protobuf end-marker guesses,
old descriptor fallback, field patches, or execution of the binary are used.
"""

import argparse
from collections import defaultdict
import hashlib
import json
import mmap
from pathlib import Path
import re
import struct

from capstone import Cs, CS_ARCH_X86, CS_MODE_64
from capstone.x86 import X86_OP_IMM, X86_OP_MEM, X86_OP_REG, X86_REG_RIP, X86_REG_RSP
from elftools.elf.elffile import ELFFile
from google.protobuf import descriptor_pb2


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def varint(number):
    result = bytearray()
    while number >= 128:
        result.append((number & 127) | 128)
        number >>= 7
    result.append(number)
    return bytes(result)


class Extractor:
    def __init__(self, binary):
        self.source = binary.open("rb")
        self.elf = ELFFile(self.source)
        if not self.elf.little_endian or self.elf.elfclass != 64 or self.elf["e_machine"] != "EM_X86_64":
            raise ValueError("this verified extractor requires the Linux/amd64 ELF")
        self.data = mmap.mmap(self.source.fileno(), 0, access=mmap.ACCESS_READ)
        self.segments = [segment for segment in self.elf.iter_segments() if segment["p_type"] == "PT_LOAD"]
        self.decoder = Cs(CS_ARCH_X86, CS_MODE_64)
        self.decoder.detail = True
        self.references = defaultdict(list)
        # A RIP-relative LEA is the start of the Go RawDescriptor slice setup.
        # The instruction decoder below verifies operands and all three stores.
        pattern = re.compile(rb"[\x48-\x4f]\x8d[\x05\x0d\x15\x1d\x25\x2d\x35\x3d]....", re.DOTALL)
        for section in self.elf.iter_sections():
            if section["sh_type"] != "SHT_PROGBITS" or not section["sh_flags"] & 4:
                continue
            start, size = section["sh_offset"], section["sh_size"]
            region = self.data[start:start + size]
            for match in pattern.finditer(region):
                pc = section["sh_addr"] + match.start()
                address = pc + 7 + struct.unpack("<i", match.group()[3:])[0]
                self.references[address].append((pc, start + match.start()))

    def address(self, offset):
        for segment in self.segments:
            if segment["p_offset"] <= offset < segment["p_offset"] + segment["p_filesz"]:
                return segment["p_vaddr"] + offset - segment["p_offset"]
        raise ValueError("descriptor bytes are outside a loadable ELF segment")

    def slice_length(self, pc, offset, address):
        instructions = list(self.decoder.disasm(self.data[offset:offset + 64], pc, count=4))
        if len(instructions) != 4 or instructions[0].mnemonic != "lea":
            return None
        pointer, store, length, capacity = instructions
        operands = pointer.operands
        if len(operands) != 2 or operands[0].type != X86_OP_REG or operands[1].type != X86_OP_MEM:
            return None
        memory = operands[1].mem
        if memory.base != X86_REG_RIP or pointer.address + pointer.size + memory.disp != address:
            return None
        register = operands[0].reg
        if any(instruction.mnemonic != "mov" or len(instruction.operands) != 2 for instruction in [store, length, capacity]):
            return None
        for instruction in [store, length, capacity]:
            destination = instruction.operands[0]
            if destination.type != X86_OP_MEM or destination.size != 8 or destination.mem.base != X86_REG_RSP or destination.mem.index:
                return None
        if store.operands[1].type != X86_OP_REG or store.operands[1].reg != register:
            return None
        slot = store.operands[0].mem.disp
        if length.operands[0].mem.disp != slot + 8 or capacity.operands[0].mem.disp != slot + 16:
            return None
        if length.operands[1].type != X86_OP_IMM or capacity.operands[1].type != X86_OP_IMM:
            return None
        size = length.operands[1].imm
        if size <= 0 or size != capacity.operands[1].imm:
            return None
        evidence = {
            "pointer_instruction_address": hex(pointer.address),
            "length_instruction_address": hex(length.address),
            "capacity_instruction_address": hex(capacity.address),
            "slice_stack_offset": slot,
            "length": size,
            "capacity": capacity.operands[1].imm,
        }
        return size, evidence

    def descriptor(self, name):
        encoded = name.encode("utf-8")
        prefix = b"\x0a" + varint(len(encoded)) + encoded
        position, matches = 0, []
        while (position := self.data.find(prefix, position)) != -1:
            address = self.address(position)
            for pc, code_offset in self.references.get(address, []):
                found = self.slice_length(pc, code_offset, address)
                if found is None:
                    continue
                size, evidence = found
                raw = self.data[position:position + size]
                descriptor = descriptor_pb2.FileDescriptorProto.FromString(raw)
                if len(raw) != size or descriptor.name != name or not descriptor.IsInitialized():
                    raise ValueError(f"invalid native descriptor slice for {name}")
                matches.append((raw, descriptor, {
                    "name": name,
                    "package": descriptor.package,
                    "raw_offset": position,
                    "raw_address": hex(address),
                    "raw_bytes": size,
                    "raw_sha256": sha256(raw),
                    "descriptor_sha256": sha256(descriptor.SerializeToString(deterministic=True)),
                    "dependencies": list(descriptor.dependency),
                    "type_builder_slice": evidence,
                }))
            position += 1
        if not matches:
            raise ValueError(f"no exact native Go TypeBuilder RawDescriptor slice found for {name}")
        if any(match[0] != matches[0][0] for match in matches[1:]):
            raise ValueError(f"conflicting native descriptor slices for {name}")
        return matches[0][1], matches[0][2]

    def closure(self, roots):
        descriptors, observations = {}, {}

        def visit(name):
            if name in descriptors:
                return
            descriptor, observation = self.descriptor(name)
            descriptors[name], observations[name] = descriptor, observation
            for dependency in descriptor.dependency:
                visit(dependency)

        for name in roots:
            visit(name)
        # Dependency-first, stable ordering makes the bundle reproducible.
        ordered, visiting, visited = [], set(), set()

        def order(name):
            if name in visiting:
                raise ValueError(f"cyclic protobuf import through {name}")
            if name in visited:
                return
            visiting.add(name)
            for dependency in sorted(descriptors[name].dependency):
                order(dependency)
            visiting.remove(name)
            visited.add(name)
            ordered.append(name)

        for name in sorted(roots):
            order(name)
        result = descriptor_pb2.FileDescriptorSet()
        for name in ordered:
            result.file.add().CopyFrom(descriptors[name])
        return result.SerializeToString(deterministic=True), [observations[name] for name in ordered]


def write_or_check(path, content, check):
    if check:
        if not path.is_file() or path.read_bytes() != content:
            raise ValueError(f"reproducibility check failed: {path}")
    else:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--profile", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--provenance", required=True, type=Path)
    parser.add_argument("--check", action="store_true", help="Compare generated files without writing")
    args = parser.parse_args()
    profile = json.loads(args.profile.read_text())
    extractor = Extractor(args.binary)
    binary_hash = sha256(extractor.data)
    if binary_hash != profile["executable_sha256"]:
        raise ValueError(f"binary SHA-256 does not match pinned CLI {profile['cli_version']}")
    content, files = extractor.closure(profile["roots"])
    provenance = {
        "format": "antigravity-native-descriptor-closure-v1",
        "profile": profile,
        "extraction_method": "Go TypeBuilder RawDescriptor slice pointer, length and capacity recovered from native x86-64 instructions; exact protobuf bytes parsed without field patches or old-schema fallback",
        "file_count": len(files),
        "descriptor_set_sha256": sha256(content),
        "descriptor_set_bytes": len(content),
        "all_imports_resolved": True,
        "scope": "Dependency-complete closure of the explicitly listed gateway and existing reference roots; not every unrelated protobuf embedded in the native executable or a claim that the gateway implements every included RPC",
        "files": files,
    }
    manifest = (json.dumps(provenance, indent=2, ensure_ascii=False) + "\n").encode()
    write_or_check(args.out, content, args.check)
    write_or_check(args.provenance, manifest, args.check)
    print(json.dumps({"mode": "check" if args.check else "write", "files": len(files), "descriptor_set_sha256": sha256(content)}))


if __name__ == "__main__":
    main()
