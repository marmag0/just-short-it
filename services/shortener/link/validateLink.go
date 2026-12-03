package link

func InitialLinkValid(link string) (bool, string) {
	if len(link) < 3 {
		return false, "fewer than 3 characters"
	} else if len(link) > 32 {
		return false, "more than 32 characters"
	}

	for i := 0; i < len(link); i++ {
		c := link[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum {
			return false, "disallowed characters"
		}
	}

	return true, ""
}

// func TargetValidation...
