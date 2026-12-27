package runtime

// The exported installers are the module boundaries used by NewWithLibraries.
// They are functions rather than mutable variables, so callers can compose a
// library list without changing the runtime's defaults for other environments.
func BaseLibrary(e *Env)      { installBase(e) }
func StringLibrary(e *Env)    { installString(e) }
func TableLibrary(e *Env)     { installTable(e) }
func MathLibrary(e *Env)      { installMath(e) }
func OSLibrary(e *Env)        { installOS(e) }
func IOLibrary(e *Env)        { installIO(e) }
func CoroutineLibrary(e *Env) { installCoroutine(e) }
func LoadLibrary(e *Env)      { installLoad(e) }
func PackageLibrary(e *Env)   { installPackage(e) }
func JSONLibrary(e *Env)      { installJSON(e) }
func HTTPLibrary(e *Env)      { installHTTP(e) }
func PkgLibrary(e *Env)       { installPkg(e) }
func Base64Library(e *Env)    { installBase64(e) }
func URLLibrary(e *Env)       { installURL(e) }
func UTF8Library(e *Env)      { installUTF8(e) }
func CryptoLibrary(e *Env)    { installCrypto(e) }
func HexLibrary(e *Env)       { installHex(e) }
func TimeLibrary(e *Env)      { installTime(e) }
func DebugLibrary(e *Env)     { installDebug(e) }

// DefaultLibraries returns the libraries installed by New, in initialization
// order. The returned slice is independent and may be changed by the caller.
func DefaultLibraries() []Library {
	return []Library{
		BaseLibrary,
		StringLibrary,
		TableLibrary,
		MathLibrary,
		OSLibrary,
		IOLibrary,
		CoroutineLibrary,
		LoadLibrary,
		JSONLibrary,
		HTTPLibrary,
		PkgLibrary,
		Base64Library,
		URLLibrary,
		UTF8Library,
		CryptoLibrary,
		HexLibrary,
		TimeLibrary,
		DebugLibrary,
	}
}
