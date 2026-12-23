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
func Base64Library(e *Env)    { installBase64(e) }
func URLLibrary(e *Env)       { installURL(e) }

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
		Base64Library,
		URLLibrary,
	}
}
