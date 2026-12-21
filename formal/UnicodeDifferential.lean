import Searchlight

open Searchlight.Boundary

-- Unnormalized scalar representatives. No Unicode implementation or property
-- table is consulted by the model. The Go side classifies the raw string.
def graphemeChar : G → Char
  | .consonant => 'क'
  | .linker => Char.ofNat 0x094D
  | .extend => Char.ofNat 0x0301
  | .zwj => Char.ofNat 0x200D
  | .pict => '🙂'
  | .ri => Char.ofNat 0x1F1E6
  | .other => 'x'

def wordChar : W → Char
  | .letter => 'a'
  | .digit => '1'
  | .quote => Char.ofNat 0x27
  | .dot => '.'
  | .extend => Char.ofNat 0x0301
  | .format => Char.ofNat 0x00AD
  | .zwj => Char.ofNat 0x200D
  | .other => '!'

def inputs {α : Type} (alphabet : List α) : Nat → List (List α)
  | 0 => [[]]
  | n+1 => (inputs alphabet n).flatMap fun xs => alphabet.map (· :: xs)

def offsets {α : Type} (joins : List α → α → List α → Bool)
    (left : List α) : List α → List Nat
  | [] => [left.length]
  | x :: xs =>
    let cuts := offsets joins (x :: left) xs
    if !left.isEmpty && joins left x xs then cuts else left.length :: cuts

def emitCase {α : Type} (tag : String) (character : α → Char)
    (joins : List α → α → List α → Bool) (xs : List α) : IO Unit := do
  let text := String.ofList (xs.map character)
  let cuts := String.intercalate " " ((offsets joins [] xs).map toString)
  IO.println s!"{tag}\t{text}\t{cuts}"

def main : IO Unit := do
  let emitG := emitCase "G" graphemeChar (fun l x _ => graphemeJoin l x)
  let emitW := emitCase "W" wordChar wordJoin
  for n in [1:5] do
    for xs in inputs [G.consonant, .linker, .extend, .zwj, .pict, .ri, .other] n do
      emitG xs
    for xs in inputs [W.letter, .digit, .quote, .dot, .extend, .format, .zwj, .other] n do
      emitW xs
  for n in [2:18] do
    let marks := List.replicate n G.extend
    emitG ([.consonant] ++ marks ++ [.linker] ++ marks ++ [.consonant])
    emitG ([.pict] ++ marks ++ [.zwj, .pict])
    emitG (List.replicate (n+3) .ri)
    emitW ([.letter] ++ List.replicate n .extend ++ [.dot] ++ List.replicate n .format ++ [.letter])
    emitW ([.digit] ++ List.replicate n .zwj ++ [.quote] ++ List.replicate n .extend ++ [.digit])
